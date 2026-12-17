package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// SocketProtector is implemented on the Kotlin side by the VpnService. Every
// outbound socket created by the engine (resolver UDP sockets, DoT/DoH TLS
// sockets, diagnostics) is passed through it so that tunnel traffic never
// loops back into the TUN device.
type SocketProtector interface {
	Protect(fd int32) bool
}

// Engine is the gomobile-bound root object.
type Engine struct {
	mu      sync.Mutex
	cfg     Config
	running bool
	ctx     context.Context
	cancel  context.CancelFunc
	clones  map[string]*clone
	order   []string
	socks   *socksServer
	udpgw   *udpgwManager
	resolvers *resolverRegistry

	startedAt time.Time
	rr        atomic.Uint64
	logs      *logRing

	protectorMu sync.RWMutex
	protector   SocketProtector

	// ifIndex, when > 0, binds every outbound engine socket to that network
	// interface (Windows IP_UNICAST_IF). The Windows sidecar sets it to the
	// physical default-route interface while a TUN adapter owns the default
	// route, so resolver/DoH/DoT traffic never loops back into the tunnel.
	ifIndex atomic.Int32
}

// SetBindInterface binds outbound engine sockets to the interface with the
// given index. 0 disables the binding. No-op outside Windows.
func (e *Engine) SetBindInterface(ifIndex int) {
	e.ifIndex.Store(int32(ifIndex))
	if ifIndex > 0 {
		e.logs.infof("engine", "outbound sockets bound to interface index %d", ifIndex)
	} else {
		e.logs.infof("engine", "outbound socket interface binding cleared")
	}
}

// NewEngine parses and validates the JSON configuration and returns an idle
// engine. Call Start to bind the SOCKS balancer and bring up clones.
func NewEngine(configJSON string) (*Engine, error) {
	cfg, err := parseConfig(configJSON)
	if err != nil {
		return nil, err
	}
	e := &Engine{
		cfg:       cfg,
		clones:    map[string]*clone{},
		resolvers: newResolverRegistry(),
		logs:      newLogRing(900, cfg.LogLevel),
	}
	e.resolvers.syncConfig(cfg)
	e.logs.infof("engine", "engine initialised with %d clone(s), strategy=%s", len(cfg.Clones), cfg.Strategy)
	return e, nil
}

// SetProtector installs the VpnService socket protector. It may be called
// before or after Start.
func (e *Engine) SetProtector(p SocketProtector) {
	e.protectorMu.Lock()
	e.protector = p
	e.protectorMu.Unlock()
}

func (e *Engine) control(network, address string, c syscall.RawConn) error {
	e.protectorMu.RLock()
	p := e.protector
	e.protectorMu.RUnlock()
	idx := int(e.ifIndex.Load())
	if p == nil && idx <= 0 {
		return nil
	}
	if err := c.Control(func(fd uintptr) {
		if p != nil {
			// The app is also excluded from the VPN, so a false return is not
			// fatal; it only means the kernel already bypasses the tunnel.
			_ = p.Protect(int32(fd))
		}
		if idx > 0 {
			bindOutboundToInterface(fd, idx)
		}
	}); err != nil {
		return fmt.Errorf("protect raw conn: %w", err)
	}
	return nil
}

// Start binds the local SOCKS5 balancer and starts every enabled clone.
func (e *Engine) Start() error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil
	}
	cfg := e.cfg
	if len(cfg.Clones) == 0 {
		e.mu.Unlock()
		return errors.New("no clones configured: add a profile and spawn at least one clone")
	}

	ctx, cancel := context.WithCancel(context.Background())
	e.ctx = ctx
	e.cancel = cancel
	e.resolvers.syncConfig(cfg)
	e.resolvers.clearClaims()
	e.clones = make(map[string]*clone, len(cfg.Clones))
	e.order = e.order[:0]
	for _, cc := range cfg.Clones {
		c := newClone(e, ctx, cc)
		e.clones[cc.ID] = c
		e.order = append(e.order, cc.ID)
	}
	e.udpgw = newUDPGWManager(e)
	e.logs.setLevel(cfg.LogLevel)
	e.mu.Unlock()

	socks, err := newSocksServer(e)
	if err != nil {
		cancel()
		e.mu.Lock()
		e.ctx, e.cancel = nil, nil
		e.clones, e.order, e.udpgw = nil, nil, nil
		e.mu.Unlock()
		e.logs.errorf("engine", "cannot bind socks balancer: %v", err)
		return fmt.Errorf("bind socks5 balancer: %w", err)
	}

	e.mu.Lock()
	e.socks = socks
	e.running = true
	e.startedAt = time.Now()
	udpgw := e.udpgw
	e.mu.Unlock()

	socks.start(ctx)
	udpgw.start(ctx)
	go e.resolverProbeLoop(ctx)

	for _, id := range cfg.Clones {
		e.mu.Lock()
		c := e.clones[id.ID]
		e.mu.Unlock()
		if c != nil {
			c.start()
		}
	}

	if cfg.Share.Enabled {
		e.logs.infof("engine", "engine started: socks5://%s (LAN share enabled, bind=%s, auth=%s), %d clone(s)",
			socks.addr(), cfg.effectiveSocksHost(), cfg.shareAuthLabel(), len(cfg.Clones))
	} else {
		e.logs.infof("engine", "engine started: socks5://%s (loopback only), %d clone(s)", socks.addr(), len(cfg.Clones))
	}
	return nil
}

// Stop tears the whole engine down. Per-clone resources are closed
// independently so a stuck clone cannot prevent the others from stopping.
func (e *Engine) Stop() error {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return nil
	}
	cancel := e.cancel
	socks := e.socks
	udpgw := e.udpgw
	clones := e.clones
	ctx := e.ctx

	e.running = false
	e.cancel = nil
	e.ctx = nil
	e.clones = nil
	e.order = nil
	e.socks = nil
	e.udpgw = nil
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if socks != nil {
		socks.close()
	}
	if udpgw != nil {
		udpgw.close()
	}
	var wg sync.WaitGroup
	for _, c := range clones {
		wg.Add(1)
		go func(c *clone) {
			defer wg.Done()
			c.stop()
		}(c)
	}
	wg.Wait()
	e.resolvers.clearClaims()
	if ctx != nil {
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	e.logs.infof("engine", "engine stopped")
	return nil
}

// Close implements the lifecycle expected by Kotlin.
func (e *Engine) Close() error { return e.Stop() }

// IsRunning reports whether the engine is currently started.
func (e *Engine) IsRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// ReconcileReport describes the non-destructive diff applied by UpdateConfig.
type ReconcileReport struct {
	Running      bool   `json:"running"`
	Started      int    `json:"started"`
	Restarted    int    `json:"restarted"`
	Kept         int    `json:"kept"`
	Removed      int    `json:"removed"`
	SocksRebound bool   `json:"socksRebound"`
	Message      string `json:"message"`
}

// UpdateConfig applies a new configuration. While running, clones whose
// per-clone fingerprint changed are restarted; a change to global transport
// tuning (buffers, cipher, timeouts, polling) recycles every clone because
// those values are only read when a session is built. New clones are started
// independently and removed clones tear down only their own resources.
func (e *Engine) UpdateConfig(configJSON string) (string, error) {
	cfg, err := parseConfig(configJSON)
	if err != nil {
		return "", err
	}

	e.mu.Lock()
	oldCfg := e.cfg
	if !e.running {
		e.cfg = cfg
		e.resolvers.syncConfig(cfg)
		e.logs.setLevel(cfg.LogLevel)
		e.mu.Unlock()
		e.logs.infof("engine", "configuration stored (%d clones); engine idle", len(cfg.Clones))
		return mustJSON(ReconcileReport{Running: false, Message: "configuration stored"}), nil
	}

	ctx := e.ctx
	old := e.clones
	newMap := make(map[string]*clone, len(cfg.Clones))
	var toStop []*clone
	var toStart []*clone
	report := ReconcileReport{Running: true}
	listenerChanged := oldCfg.listenerFingerprint() != cfg.listenerFingerprint()
	transportChanged := oldCfg.transportFingerprint() != cfg.transportFingerprint()
	if transportChanged {
		e.logs.infof("engine", "transport tuning changed; recycling all clones")
	}
	if listenerChanged {
		e.logs.infof("engine", "listener configuration changed (share=%t bind=%s socksPort=%d auth=%s); rebinding SOCKS listener without recycling clones",
			cfg.Share.Enabled, cfg.effectiveSocksHost(), cfg.effectiveSocksPort(), cfg.shareAuthLabel())
	}

	for _, cc := range cfg.Clones {
		if existing, ok := old[cc.ID]; ok {
			if !transportChanged && existing.fingerprint == fingerprintClone(cc) {
				newMap[cc.ID] = existing
				report.Kept++
				continue
			}
			toStop = append(toStop, existing)
			fresh := newClone(e, ctx, cc)
			newMap[cc.ID] = fresh
			toStart = append(toStart, fresh)
			report.Restarted++
			continue
		}
		fresh := newClone(e, ctx, cc)
		newMap[cc.ID] = fresh
		toStart = append(toStart, fresh)
		report.Started++
	}
	for id, existing := range old {
		if _, keep := newMap[id]; !keep {
			toStop = append(toStop, existing)
			report.Removed++
		}
	}

	e.cfg = cfg
	e.clones = newMap
	e.order = e.order[:0]
	for _, cc := range cfg.Clones {
		e.order = append(e.order, cc.ID)
	}
	e.resolvers.syncConfig(cfg)
	e.logs.setLevel(cfg.LogLevel)
	e.mu.Unlock()

	if listenerChanged {
		report.SocksRebound = e.rebindSocks()
	}

	var stopWG sync.WaitGroup
	for _, c := range toStop {
		stopWG.Add(1)
		go func(c *clone) {
			defer stopWG.Done()
			e.logs.infof("engine", "reconcile: stopping clone %s", c.cfg.Name)
			c.stop()
		}(c)
	}
	stopWG.Wait()
	for _, c := range toStart {
		c.start()
	}

	if oldCfg.listenerFingerprint() != cfg.listenerFingerprint() && !report.SocksRebound {
		e.logs.warnf("engine", "SOCKS listener bind change did not complete; active sessions kept the previous listener")
	}
	if oldCfg.UdpGwEnabled != cfg.UdpGwEnabled || oldCfg.UdpGwPort != cfg.UdpGwPort || oldCfg.UdpGwRemote != cfg.UdpGwRemote {
		e.rebindUDPGW()
	}

	report.Message = fmt.Sprintf("applied: %d kept, %d restarted, %d started, %d removed",
		report.Kept, report.Restarted, report.Started, report.Removed)
	e.logs.infof("engine", "reconcile: %s", report.Message)
	return mustJSON(report), nil
}

func (e *Engine) rebindSocks() bool {
	e.mu.Lock()
	old := e.socks
	e.socks = nil
	ctx := e.ctx
	running := e.running
	e.mu.Unlock()
	if old != nil {
		old.close()
	}
	if !running || ctx == nil {
		return old != nil
	}
	fresh, err := newSocksServer(e)
	if err != nil {
		e.logs.errorf("engine", "socks rebind failed: %v", err)
		return false
	}
	e.mu.Lock()
	e.socks = fresh
	cfg := e.cfg
	e.mu.Unlock()
	fresh.start(ctx)
	authLabel := "none"
	if enabled, _, _ := cfg.effectiveShareAuth(); enabled {
		authLabel = ShareAuthUserPass
	}
	e.logs.infof("engine", "socks balancer rebound on %s (share=%t, auth=%s)", fresh.addr(), cfg.Share.Enabled, authLabel)
	return true
}

func (e *Engine) rebindUDPGW() {
	e.mu.Lock()
	old := e.udpgw
	ctx := e.ctx
	e.udpgw = newUDPGWManager(e)
	fresh := e.udpgw
	e.mu.Unlock()
	if old != nil {
		old.close()
	}
	if ctx != nil {
		fresh.start(ctx)
	}
	e.logs.infof("engine", "udpgw bridge reconfigured")
}

// NotifyNetworkChange is called from the Android ConnectivityManager callback.
// Clones reconnect promptly instead of waiting for backoff timers.
func (e *Engine) NotifyNetworkChange() {
	cfg := e.config()
	if !cfg.AutoReconnect {
		e.logs.infof("engine", "network change ignored (automatic reconnect disabled)")
		return
	}
	e.mu.Lock()
	clones := e.cloneSliceLocked()
	e.mu.Unlock()
	nudged := 0
	for _, c := range clones {
		if c.reconnectOnNetworkChange() {
			nudged++
		}
	}
	e.logs.infof("engine", "network change: nudging %d healthy clone(s) to reconnect", nudged)
}

// ResetStats zeroes every traffic counter without touching active sessions.
func (e *Engine) ResetStats() {
	e.mu.Lock()
	clones := e.cloneSliceLocked()
	udpgw := e.udpgw
	e.mu.Unlock()
	now := time.Now()
	for _, c := range clones {
		c.resetStats(now)
	}
	if udpgw != nil {
		udpgw.resetStats()
	}
	e.logs.infof("engine", "traffic counters reset")
}

// DrainLogs returns and clears the pending log buffer as a JSON array.
func (e *Engine) DrainLogs() string {
	return mustJSON(e.logs.drain())
}

// Snapshot returns the full telemetry document as JSON.
func (e *Engine) Snapshot() string {
	e.mu.Lock()
	running := e.running
	startedAt := e.startedAt
	cfg := e.cfg
	clones := e.cloneSliceLocked()
	udpgw := e.udpgw
	share := e.shareSnapshotLocked()
	e.mu.Unlock()

	socksAddr := share.SocksAddr
	if socksAddr == "" {
		socksAddr = net.JoinHostPort(cfg.effectiveSocksHost(), strconv.Itoa(cfg.effectiveSocksPort()))
	}
	snap := Snapshot{
		Running:     running,
		Version:     Version(),
		Strategy:    cfg.Strategy,
		SocksAddr:   socksAddr,
		Share:       share,
		StartedAtMs: startedAtMs(running, startedAt),
		Clones:      make([]CloneSnapshot, 0, len(clones)),
		Resolvers:   e.resolvers.snapshot(cfg),
	}
	now := time.Now()
	for _, c := range clones {
		cs := c.snapshot(now)
		snap.Clones = append(snap.Clones, cs)
		snap.Total++
		if cs.Enabled {
			snap.Active++
		}
		if cs.State == string(StateHealthy) {
			snap.Healthy++
		}
		snap.TotalTxBytes += cs.TxBytes
		snap.TotalRxBytes += cs.RxBytes
		snap.TxBps += cs.TxBps
		snap.RxBps += cs.RxBps
		snap.ActiveConns += cs.ActiveConns
		snap.TotalConns += cs.TotalConns
	}
	if udpgw != nil {
		snap.UdpGw = udpgw.snapshot()
	} else {
		snap.UdpGw = inactiveUDPGWSnapshot(cfg)
	}
	return mustJSON(snap)
}

func (e *Engine) shareSnapshotLocked() ShareSnapshot {
	cfg := e.cfg
	authEnabled, _, _ := cfg.effectiveShareAuth()
	host := cfg.effectiveSocksHost()
	port := cfg.effectiveSocksPort()
	socksAddr := net.JoinHostPort(host, strconv.Itoa(port))
	active := false
	if e.running && e.socks != nil {
		socksAddr = e.socks.addr()
		active = true
	}
	httpAddr := net.JoinHostPort(host, strconv.Itoa(cfg.Share.HttpPort))
	authMode := ShareAuthNone
	if authEnabled {
		authMode = ShareAuthUserPass
	}
	return ShareSnapshot{
		Enabled:   cfg.Share.Enabled,
		Active:    active && cfg.Share.Enabled,
		Bind:      host,
		SocksAddr: socksAddr,
		SocksPort: port,
		HttpAddr:  httpAddr,
		HttpPort:  cfg.Share.HttpPort,
		AuthMode:  authMode,
		HasAuth:   authEnabled,
	}
}

// RecoverClone clears the failure state of one clone and wakes its supervisor
// so it reconnects immediately without touching any other clone.
func (e *Engine) RecoverClone(cloneID string) bool {
	c := e.cloneByID(cloneID)
	if c == nil {
		return false
	}
	c.recover()
	return true
}

func (e *Engine) cloneSliceLocked() []*clone {
	out := make([]*clone, 0, len(e.order))
	for _, id := range e.order {
		if c, ok := e.clones[id]; ok && c != nil {
			out = append(out, c)
		}
	}
	return out
}

func (e *Engine) cloneList() []*clone {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cloneSliceLocked()
}

func (e *Engine) cloneByID(id string) *clone {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.clones[id]
}

func (e *Engine) config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

// pickClone chooses a healthy clone according to the configured strategy.
// `exclude` contains clone ids already attempted for the current connection.
func (e *Engine) pickClone(exclude map[string]bool) *clone {
	e.mu.Lock()
	clones := e.cloneSliceLocked()
	strategy := e.cfg.Strategy
	rr := e.rr.Add(1)
	e.mu.Unlock()

	if len(clones) == 0 {
		return nil
	}

	healthy := make([]*clone, 0, len(clones))
	degraded := make([]*clone, 0, len(clones))
	for _, c := range clones {
		switch {
		case c.usable(exclude):
			healthy = append(healthy, c)
		case c.degradedUsable(exclude):
			degraded = append(degraded, c)
		}
	}
	candidates := healthy
	if len(candidates) == 0 {
		candidates = degraded
	}
	if len(candidates) == 0 {
		return nil
	}

	switch strategy {
	case StrategyLeastConn:
		best := candidates[0]
		for _, c := range candidates[1:] {
			if c.activeLoad() < best.activeLoad() {
				best = c
			}
		}
		return best
	case StrategyLatency:
		best := candidates[0]
		bestScore := best.latencyScore()
		for _, c := range candidates[1:] {
			if score := c.latencyScore(); score < bestScore {
				best, bestScore = c, score
			}
		}
		return best
	case StrategyFailover:
		sort.SliceStable(candidates, func(i, j int) bool {
			if candidates[i].priority() == candidates[j].priority() {
				return candidates[i].latencyScore() < candidates[j].latencyScore()
			}
			return candidates[i].priority() < candidates[j].priority()
		})
		return candidates[0]
	case StrategyAdaptive:
		best := candidates[0]
		bestScore := best.adaptiveScore()
		for _, c := range candidates[1:] {
			if score := c.adaptiveScore(); score < bestScore {
				best, bestScore = c, score
			}
		}
		return best
	default:
		ring := make([]*clone, 0, len(candidates)*2)
		for _, c := range candidates {
			repeat := c.weight()
			if repeat < 1 {
				repeat = 1
			}
			if repeat > 5 {
				repeat = 5
			}
			for i := 0; i < repeat; i++ {
				ring = append(ring, c)
			}
		}
		return ring[int(rr)%len(ring)]
	}
}

// dialViaAny implements pre-stream failover: up to three distinct healthy
// clones are tried before the SOCKS client is told the request failed.
func (e *Engine) dialViaAny(ctx context.Context, addr string) (net.Conn, *clone, error) {
	tried := map[string]bool{}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		c := e.pickClone(tried)
		if c == nil {
			break
		}
		tried[c.cfg.ID] = true
		conn, err := c.dial(ctx, addr)
		if err == nil {
			e.logs.debugf("socks", "connected %s via clone %s", addr, c.cfg.Name)
			return conn, c, nil
		}
		lastErr = err
		if isNonTransportDialError(err) {
			e.logs.debugf("socks", "clone %s could not reach %s: %v (trying next)", c.cfg.Name, addr, err)
		} else {
			c.noteFailure(err)
			e.logs.warnf("socks", "clone %s failed dial %s: %v (trying next)", c.cfg.Name, addr, err)
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no healthy clone available")
	}
	return nil, nil, lastErr
}

func (e *Engine) deliverUDP(src *net.UDPAddr, payload []byte, client *net.UDPAddr) {
	e.mu.Lock()
	s := e.socks
	e.mu.Unlock()
	if s != nil {
		s.deliverUDP(src, payload, client)
	}
}

func (e *Engine) udpgwCloneDown(id string) {
	e.mu.Lock()
	m := e.udpgw
	e.mu.Unlock()
	if m != nil {
		m.onCloneDown(id)
	}
}

// udpResolver returns a *net.Resolver whose upstream sockets are protected.
func (e *Engine) udpResolver() *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			d := &net.Dialer{Timeout: 6 * time.Second, Control: e.control}
			return d.DialContext(ctx, network, address)
		},
	}
}

// dnsResolver is the resolver handed to the dnstt client and diagnostics so
// hostname lookups travel through the same protected/bound sockets as the
// tunnel itself.
func (e *Engine) dnsResolver() *net.Resolver {
	if e.ifIndex.Load() <= 0 {
		// Without interface binding the OS resolver is fine and matches the
		// original Android behaviour (app excluded from the VPN).
		return nil
	}
	return e.udpResolver()
}

func lookupHost(ctx context.Context, r *net.Resolver, host string) ([]net.IP, error) {
	host = strings.TrimSpace(host)
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	addrs, err := r.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no addresses for %s", host)
	}
	return out, nil
}

func startedAtMs(running bool, t time.Time) int64 {
	if !running || t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
