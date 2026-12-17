package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dnsttclient "github.com/emmaneyboy/multdnstt/core/dnsttclient"
	"golang.org/x/crypto/ssh"
)

// HealthState is the isolated health of a single clone. One clone can be
// quarantined while every other clone keeps serving traffic.
type HealthState string

const (
	StateDisabled     HealthState = "disabled"
	StateConnecting   HealthState = "connecting"
	StateHealthy      HealthState = "healthy"
	StateDegraded     HealthState = "degraded"
	StateReconnecting HealthState = "reconnecting"
	StateQuarantined  HealthState = "quarantined"
	StateStopped      HealthState = "stopped"
)

const (
	quarantineAfter    = 5
	quarantineDuration = 30 * time.Second
	minProbeInterval   = 10 * time.Second
	dialTimeout        = 20 * time.Second
	sshHandshakeGrace  = 5 * time.Second
	probeTimeout       = 15 * time.Second
	degradeAfter       = 2 // consecutive transport probe failures before showing Degraded
	recycleAfter       = 3 // consecutive failures before recycling the whole transport
)

var (
	errNotConnected = errors.New("clone transport not connected")
	errDialTimeout  = errors.New("direct-tcpip dial timeout")
)

type cloneSession struct {
	ssh         *ssh.Client
	tunnel      *dnsttclient.Tunnel
	stream      net.Conn
	resolver    string
	resolverKey string
	resolverCfg ResolverConfig
}

type dialResult struct {
	conn net.Conn
	err  error
}

// clone is one isolated dnstt + SSH transport.
type clone struct {
	engine      *Engine
	parent      context.Context
	cfg         CloneConfig
	fingerprint string

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu           sync.RWMutex
	state        HealthState
	lastErr      string
	resolver     string
	resolverKey  string
	latencyMs    int64
	failures     int
	softFailures int
	startedAt    time.Time
	sess         *cloneSession

	txBytes     atomic.Int64
	rxBytes     atomic.Int64
	activeConns atomic.Int64
	totalConns  atomic.Int64
	attempt     atomic.Uint64
	lastSuccess atomic.Int64 // UnixNano of the last successful direct-tcpip dial

	rateMu     sync.Mutex
	txBps      float64
	rxBps      float64
	lastTx     int64
	lastRx     int64
	lastSample time.Time

	compressionNotice sync.Once
	notify            chan struct{}
}

func newClone(e *Engine, parent context.Context, cfg CloneConfig) *clone {
	initial := StateReconnecting
	if !cfg.Enabled {
		initial = StateDisabled
	}
	return &clone{
		engine:      e,
		parent:      parent,
		cfg:         cfg,
		fingerprint: fingerprintClone(cfg),
		state:       initial,
		notify:      make(chan struct{}, 1),
	}
}

func (c *clone) connectTimeout() time.Duration {
	seconds := c.engine.config().ConnectTimeoutSec
	if seconds <= 0 {
		return dialTimeout
	}
	return time.Duration(seconds) * time.Second
}

func (c *clone) start() {
	if c.parent == nil || c.parent.Err() != nil {
		return
	}
	if !c.cfg.Enabled {
		c.setState(StateDisabled, "")
		return
	}
	c.ctx, c.cancel = context.WithCancel(c.parent)
	c.wg.Add(1)
	go c.supervise()
}

func (c *clone) stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.closeSession()
	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
	}
	c.setState(StateStopped, "")
}

func (c *clone) logf(level, format string, args ...any) {
	c.engine.logs.add(level, scopeFor(c.cfg.Name), fmt.Sprintf(format, args...))
}

// supervise is the fault-isolation boundary of one clone.
func (c *clone) supervise() {
	defer c.wg.Done()
	backoff := time.Second

	for {
		if c.ctx.Err() != nil {
			c.setState(StateStopped, "")
			return
		}
		if !c.cfg.Enabled {
			c.setState(StateDisabled, "")
			if !c.sleep(10 * time.Second) {
				return
			}
			continue
		}

		c.setState(StateConnecting, "")
		c.logf("info", "bringing up dnstt + ssh transport")
		connectCtx, cancel := context.WithTimeout(c.ctx, c.connectTimeout())
		sess, err := c.connect(connectCtx)
		cancel()
		if err != nil {
			if c.ctx.Err() != nil {
				c.setState(StateStopped, "")
				return
			}
			failures := c.fail(err)
			limit := c.engine.config().MaxReconnect
			c.logf("warn", "connect failed (%d%s): %v", failures, reconnectLimitLabel(limit), err)
			if limit > 0 && failures >= limit {
				c.setState(StateQuarantined, err.Error())
				c.logf("warn", "clone quarantined for %s after %d failed attempts; other clones keep serving traffic", quarantineDuration, failures)
				c.resetFailures()
				if !c.sleep(quarantineDuration) {
					return
				}
				backoff = time.Second
				continue
			}
			c.setState(StateReconnecting, err.Error())
			if !c.sleep(backoff) {
				return
			}
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
			continue
		}

		backoff = time.Second
		c.installSession(sess)
		c.setState(StateHealthy, "")
		c.drainNotify()

		probeCtx, cancel := context.WithTimeout(c.ctx, probeTimeout)
		probeErr := c.probe(probeCtx)
		cancel()
		if probeErr != nil {
			if isTargetChannelError(probeErr) {
				c.logf("debug", "keep-alive target unreachable, transport is healthy: %v", probeErr)
			} else {
				c.logf("warn", "initial keep-alive probe failed: %v", probeErr)
			}
		} else {
			c.logf("info", "healthy via resolver %s (rtt %dms)", sess.resolver, c.latency())
		}

		c.runHealthy()
		c.closeSession()
		if c.ctx.Err() != nil {
			c.setState(StateStopped, "")
			return
		}
		c.setState(StateReconnecting, c.lastError())
		c.logf("warn", "session dropped, reconnecting")
		if !c.sleep(500 * time.Millisecond) {
			return
		}
	}
}

func (c *clone) runHealthy() {
	interval := time.Duration(c.engine.config().KeepAliveSeconds) * time.Second
	if interval < minProbeInterval {
		interval = minProbeInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	probeFailures := 0

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.notify:
			c.logf("info", "reconnect requested by engine")
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, probeTimeout)
			err := c.probe(ctx)
			cancel()
			if err != nil {
				// A rejected direct-tcpip channel means sshd answered but the
				// target/ACL could not be reached. The DNS tunnel and SSH
				// transport are still alive, so this must not degrade the clone.
				if isTargetChannelError(err) {
					c.logf("debug", "keep-alive target unreachable, transport remains healthy: %v", err)
					probeFailures = 0
					if c.stateNow() == StateDegraded {
						c.setState(StateHealthy, "")
						c.logf("info", "clone recovered (ssh transport reachable)")
					}
					continue
				}
				recentWindow := interval * 2
				if recentWindow > 30*time.Second {
					recentWindow = 30 * time.Second
				}
				if c.recentSuccess(recentWindow) {
					// Real proxied traffic opened a channel recently, so this
					// probe timeout is congestion rather than a dead transport.
					c.logf("debug", "keep-alive probe timed out but traffic succeeded recently; keeping healthy: %v", err)
					probeFailures = 0
					if c.stateNow() == StateDegraded {
						c.setState(StateHealthy, "")
						c.logf("info", "clone recovered (recent proxied traffic)")
					}
					continue
				}
				probeFailures++
				c.setErr(err)
				c.logf("warn", "keep-alive probe failed (%d/%d): %v", probeFailures, recycleAfter, err)
				if probeFailures >= recycleAfter {
					c.setState(StateReconnecting, err.Error())
					return
				}
				// Keep a clone in rotation for one transient miss. Only mark it
				// degraded after a second consecutive transport failure.
				if probeFailures >= degradeAfter {
					c.setState(StateDegraded, err.Error())
				}
				continue
			}
			probeFailures = 0
			if c.stateNow() == StateDegraded {
				c.setState(StateHealthy, "")
				c.logf("info", "clone recovered")
			}
		}
	}
}

func (c *clone) connect(ctx context.Context) (*cloneSession, error) {
	cfg := c.engine.config()
	if strings.TrimSpace(c.cfg.Domain) == "" {
		return nil, errors.New("profile has no dnstt domain")
	}
	if strings.TrimSpace(c.cfg.PublicKey) == "" {
		return nil, errors.New("profile has no dnstt public key")
	}
	// Choose the healthiest resolver in this clone's pool. The registry
	// blends probe RTT, recent failures/timeouts, soft failures, in-use load
	// and optional probe-on-connect so clones spread across healthy resolvers
	// instead of all sticking to one throttled resolver.
	var resolver *ResolverConfig
	if c.engine != nil && c.engine.resolvers != nil {
		if picked := c.engine.resolvers.pickForConnect(ctx, c.engine, c.cfg.Resolvers, c.cfg.ID); picked != nil {
			cp := *picked
			resolver = &cp
		}
	} else {
		resolver = c.cfg.resolverFor(c.attempt.Add(1) - 1)
	}
	if resolver == nil {
		return nil, errors.New("no enabled resolvers assigned to this clone")
	}
	resKey := resolverKey(*resolver)

	logf := func(level, format string, args ...any) {
		c.logf(level, "dnstt: "+format, args...)
	}
	if cfg.Compression {
		c.compressionNotice.Do(func() {
			c.logf("warn", "compression is enabled in settings but the dnstt/SSH transport negotiates no stream compression; continuing uncompressed")
		})
	}
	dialStart := time.Now()
	tunnel, err := dnsttclient.Dial(ctx, dnsttclient.Options{
		Domain:       c.cfg.Domain,
		PublicKey:    c.cfg.PublicKey,
		ResolverType: resolver.Type,
		ResolverAddr: resolver.Address,
		UTLS:         cfg.UTLS,
		Control:      c.engine.control,
		// On Windows the caller passes the engine resolver so DoH/DoT host
		// names and UDP resolver host names are looked up through sockets bound
		// to the physical interface even while a TUN default route is active.
		Resolver:           c.engine.dnsResolver(),
		Logf:               logf,
		SendBufferBytes:    cfg.sendBufferBytes(),
		RecvBufferBytes:    cfg.recvBufferBytes(),
		TCPNoDelay:         cfg.TCPNoDelay,
		KCPNoDelay:         cfg.KCPNoDelay,
		ConnectTimeout:     c.connectTimeout(),
		DNSPollInterval:    time.Duration(cfg.DNSPollIntervalMs) * time.Millisecond,
		DNSMaxPollInterval: time.Duration(cfg.DNSMaxPollIntervalMs) * time.Millisecond,
	})
	if err != nil {
		if c.engine != nil && c.engine.resolvers != nil {
			c.engine.resolvers.recordFailure(*resolver, err, isTimeoutError(err))
			if isTimeoutError(err) {
				c.logf("debug", "resolver %s timed out after %dms", resolverLabel(*resolver), time.Since(dialStart).Milliseconds())
			}
		}
		return nil, fmt.Errorf("dnstt %s via %q: %w", resolver.Type, resolver.Name, err)
	}
	if c.engine != nil && c.engine.resolvers != nil {
		c.engine.resolvers.recordSuccess(*resolver, 0)
	}

	stream, err := tunnel.OpenStream()
	if err != nil {
		_ = tunnel.Close()
		return nil, fmt.Errorf("open dnstt stream: %w", err)
	}

	sshClient, err := c.handshakeSSH(ctx, stream)
	if err != nil {
		_ = stream.Close()
		_ = tunnel.Close()
		return nil, fmt.Errorf("ssh handshake: %w", err)
	}

	return &cloneSession{
		ssh:         sshClient,
		tunnel:      tunnel,
		stream:      stream,
		resolver:    resolver.Address,
		resolverKey: resKey,
		resolverCfg: *resolver,
	}, nil
}

func (c *clone) handshakeSSH(ctx context.Context, stream net.Conn) (*ssh.Client, error) {
	auths := make([]ssh.AuthMethod, 0, 2)
	if key := strings.TrimSpace(c.cfg.SSHPrivateKey); key != "" {
		signer, err := ssh.ParsePrivateKey([]byte(key))
		if err != nil {
			c.logf("warn", "ssh private key could not be parsed: %v", err)
		} else {
			auths = append(auths, ssh.PublicKeys(signer))
		}
	}
	if c.cfg.SSHPassword != "" || len(auths) == 0 {
		auths = append(auths, ssh.Password(c.cfg.SSHPassword))
	}

	sshCfg := &ssh.ClientConfig{
		User: c.cfg.SSHUser,
		Auth: auths,
		// dnstt endpoints are usually self-hosted and the tunnel is already
		// authenticated by the Noise public key, so host key pinning is
		// intentionally relaxed here. Pin keys in production deployments.
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}
	if ciphers := sshCipherPreference(c.engine.config().Cipher); len(ciphers) > 0 {
		sshCfg.Ciphers = ciphers
	}

	timeout := c.connectTimeout()
	_ = stream.SetDeadline(time.Now().Add(timeout))
	type result struct {
		client *ssh.Client
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		conn, chans, reqs, err := ssh.NewClientConn(stream, c.cfg.effectiveSSHAddr(), sshCfg)
		if err != nil {
			ch <- result{nil, err}
			return
		}
		ch <- result{ssh.NewClient(conn, chans, reqs), nil}
	}()

	select {
	case <-ctx.Done():
		_ = stream.Close()
		return nil, ctx.Err()
	case <-time.After(timeout + sshHandshakeGrace):
		_ = stream.Close()
		return nil, errors.New("ssh handshake timed out")
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		_ = stream.SetDeadline(time.Time{})
		return r.client, nil
	}
}

func (c *clone) installSession(sess *cloneSession) {
	c.mu.Lock()
	c.sess = sess
	c.resolver = sess.resolver
	c.resolverKey = sess.resolverKey
	c.lastErr = ""
	c.startedAt = time.Now()
	c.mu.Unlock()
	if c.engine != nil && c.engine.resolvers != nil {
		c.engine.resolvers.claimResolver(c.cfg.ID, sess.resolverCfg)
	}
}

func (c *clone) closeSession() {
	c.mu.Lock()
	sess := c.sess
	c.sess = nil
	c.mu.Unlock()
	if sess == nil {
		return
	}
	if c.engine != nil && c.engine.resolvers != nil {
		c.engine.resolvers.releaseResolver(c.cfg.ID)
	}
	if sess.ssh != nil {
		_ = sess.ssh.Close()
	}
	if sess.tunnel != nil {
		_ = sess.tunnel.Close()
	}
	if sess.stream != nil {
		_ = sess.stream.Close()
	}
	c.engine.udpgwCloneDown(c.cfg.ID)
}

func (c *clone) probe(ctx context.Context) error {
	target := c.cfg.effectiveKeepAlive(c.engine.config().KeepAliveTarget)
	start := time.Now()
	conn, err := c.dialRaw(ctx, target)
	if err != nil {
		// Transport-alive signals (recent proxied traffic or a target/ACL
		// rejection) must not downgrade resolver health.
		if !isTargetChannelError(err) && !c.recentSuccess(30*time.Second) && c.engine != nil && c.engine.resolvers != nil {
			if key := c.currentResolverKey(); key != "" {
				c.engine.resolvers.recordFailureByKey(key, err, isTimeoutError(err))
			}
		}
		return err
	}
	_ = conn.Close()
	latency := time.Since(start)
	c.mu.Lock()
	c.latencyMs = latency.Milliseconds()
	c.lastErr = ""
	sess := c.sess
	c.mu.Unlock()
	if c.engine != nil && c.engine.resolvers != nil && sess != nil {
		c.engine.resolvers.recordSuccess(sess.resolverCfg, latency)
	}
	c.noteSuccess()
	return nil
}

func (c *clone) currentResolverKey() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.resolverKey != "" {
		return c.resolverKey
	}
	if c.sess != nil {
		return c.sess.resolverKey
	}
	return ""
}

func (c *clone) dialRaw(ctx context.Context, addr string) (net.Conn, error) {
	c.mu.RLock()
	sess := c.sess
	c.mu.RUnlock()
	if sess == nil || sess.ssh == nil {
		return nil, errNotConnected
	}
	ch := make(chan dialResult, 1)
	go func() {
		conn, err := sess.ssh.Dial("tcp", addr)
		ch <- dialResult{conn: conn, err: err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		return r.conn, nil
	case <-ctx.Done():
		go drainDial(ch)
		return nil, ctx.Err()
	case <-time.After(c.connectTimeout()):
		go drainDial(ch)
		return nil, errDialTimeout
	}
}

func drainDial(ch <-chan dialResult) {
	if r, ok := <-ch; ok && r.conn != nil {
		_ = r.conn.Close()
	}
}

// dial opens a counted, pooled direct-tcpip channel through this clone.
func (c *clone) dial(ctx context.Context, addr string) (net.Conn, error) {
	conn, err := c.dialRaw(ctx, addr)
	if err != nil {
		return nil, err
	}
	c.markTraffic()
	c.activeConns.Add(1)
	c.totalConns.Add(1)
	return &countingConn{Conn: conn, c: c}, nil
}

// markTraffic records a real proxied channel. Health probes do not call this,
// so an idle clone still detects a genuinely dead transport quickly.
func (c *clone) markTraffic() {
	c.lastSuccess.Store(time.Now().UnixNano())
	c.noteSuccess()
	if c.engine != nil && c.engine.resolvers != nil {
		if key := c.currentResolverKey(); key != "" {
			c.engine.resolvers.recordSuccessByKey(key, 0)
		}
	}
}

// recentSuccess reports whether a real SOCKS direct-tcpip channel was opened
// recently. A channel open proves the DNS + SSH transport is alive even if a
// keep-alive probe times out.
func (c *clone) recentSuccess(window time.Duration) bool {
	last := c.lastSuccess.Load()
	if last <= 0 {
		return false
	}
	return time.Since(time.Unix(0, last)) <= window
}

func (c *clone) setState(state HealthState, errText string) {
	c.mu.Lock()
	c.state = state
	if errText != "" {
		c.lastErr = errText
	}
	if state == StateHealthy {
		c.failures = 0
		c.softFailures = 0
	}
	c.mu.Unlock()
}

func (c *clone) setErr(err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	c.lastErr = err.Error()
	c.mu.Unlock()
}

func (c *clone) fail(err error) int {
	c.mu.Lock()
	c.failures++
	c.lastErr = err.Error()
	n := c.failures
	c.mu.Unlock()
	return n
}

// isTargetChannelError reports whether sshd rejected a direct-tcpip request
// (unreachable target, ACL, channel limit). In that case the tunnel and SSH
// transport are demonstrably alive, so it must not count towards clone health.
func isTargetChannelError(err error) bool {
	var oce *ssh.OpenChannelError
	return errors.As(err, &oce)
}

// isNonTransportDialError filters out failures caused by the destination or by
// a caller timeout. Counting those as clone failures made busy/unreachable
// websites recycle healthy DNS transports.
func isNonTransportDialError(err error) bool {
	if isTargetChannelError(err) {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// noteFailure is the soft-failure path used when an established stream dies.
// Three soft failures within the probe window force a transport recycle.
func (c *clone) noteFailure(err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	c.softFailures++
	c.lastErr = err.Error()
	n := c.softFailures
	c.mu.Unlock()
	if c.engine != nil && c.engine.resolvers != nil {
		if key := c.currentResolverKey(); key != "" {
			c.engine.resolvers.recordSoftByKey(key)
		}
	}
	if n >= 3 {
		c.triggerReconnect()
	}
}

// recover resets the failure streak and wakes the supervisor so a quarantined
// or backing-off tunnel retries immediately. Other tunnels are untouched.
func (c *clone) recover() {
	c.resetFailures()
	c.mu.Lock()
	c.lastErr = ""
	c.mu.Unlock()
	c.triggerReconnect()
}

// noteSuccess decays soft failures whenever a real channel opens, so errors
// spread over hours do not accumulate into a spurious transport recycle.
func (c *clone) noteSuccess() {
	c.mu.Lock()
	c.softFailures = 0
	c.mu.Unlock()
}

func (c *clone) resetFailures() {
	c.mu.Lock()
	c.failures = 0
	c.softFailures = 0
	c.mu.Unlock()
}

func reconnectLimitLabel(limit int) string {
	if limit <= 0 {
		return ""
	}
	return fmt.Sprintf("/%d", limit)
}

func sshCipherPreference(cipher string) []string {
	var preferred string
	switch cipher {
	case "chacha20-poly1305":
		preferred = ssh.CipherChaCha20Poly1305
	case "aes128-gcm":
		preferred = ssh.CipherAES128GCM
	case "aes256-gcm":
		preferred = ssh.CipherAES256GCM
	case "aes128-ctr":
		preferred = ssh.CipherAES128CTR
	case "aes192-ctr":
		preferred = ssh.CipherAES192CTR
	case "aes256-ctr":
		preferred = ssh.CipherAES256CTR
	default:
		return nil
	}
	supported := ssh.SupportedAlgorithms().Ciphers
	out := make([]string, 0, len(supported)+1)
	out = append(out, preferred)
	for _, candidate := range supported {
		if candidate != preferred {
			out = append(out, candidate)
		}
	}
	return out
}

// adaptiveScore blends measured latency, active load, consecutive/soft
// failures, priority, configured weight, short-term throughput progress and
// the current resolver's health score. Lower is better. An unmeasured clone is
// treated as a mid-latency candidate so it is probed without being preferred
// over a known healthy clone.
func (c *clone) adaptiveScore() int64 {
	c.mu.RLock()
	latency := c.latencyMs
	failures := c.failures
	softFailures := c.softFailures
	priority := c.cfg.Priority
	weight := c.cfg.Weight
	state := c.state
	resolverKey := c.resolverKey
	c.mu.RUnlock()

	if latency <= 0 {
		latency = 500
	}
	if state == StateDegraded {
		latency += 800
	} else if state == StateReconnecting || state == StateConnecting || state == StateQuarantined {
		latency += 3000
	}
	if weight < 1 {
		weight = 1
	}
	c.rateMu.Lock()
	throughput := c.txBps + c.rxBps
	c.rateMu.Unlock()

	score := latency + c.activeLoad()*250
	score += int64(failures) * 2000
	score += int64(softFailures) * 1000
	score += int64(priority) * 50
	// Short-term throughput proves a path is currently moving data; cap the
	// bonus so a busy tunnel never completely masks failures.
	bonus := int64(throughput / 20000)
	if bonus > 200 {
		bonus = 200
	}
	score -= bonus
	if c.engine != nil && c.engine.resolvers != nil && resolverKey != "" {
		if rs := c.engine.resolvers.scoreByKey(resolverKey); rs > 0 {
			score += (rs - 100) / 4
		}
	}
	if score < 10 {
		score = 10
	}
	score = score * 10 / int64(weight)
	return score
}

func (c *clone) triggerReconnect() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *clone) reconnectOnNetworkChange() bool {
	c.mu.RLock()
	reconnect := c.sess != nil && (c.state == StateHealthy || c.state == StateDegraded)
	c.mu.RUnlock()
	if !reconnect {
		return false
	}
	c.triggerReconnect()
	return true
}

func (c *clone) drainNotify() {
	select {
	case <-c.notify:
	default:
	}
}

func (c *clone) stateNow() HealthState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

func (c *clone) lastError() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastErr
}

func (c *clone) latency() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.latencyMs
}

func (c *clone) latencyScore() int64 {
	c.mu.RLock()
	l := c.latencyMs
	c.mu.RUnlock()
	if l <= 0 {
		return 500 + c.activeLoad()*25
	}
	return l + c.activeLoad()*10
}

func (c *clone) activeLoad() int64 {
	return c.activeConns.Load()
}

func (c *clone) priority() int {
	return c.cfg.Priority
}

func (c *clone) weight() int {
	return c.cfg.Weight
}

func (c *clone) usable(exclude map[string]bool) bool {
	if exclude != nil && exclude[c.cfg.ID] {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg.Enabled && c.state == StateHealthy && c.sess != nil
}

func (c *clone) degradedUsable(exclude map[string]bool) bool {
	if exclude != nil && exclude[c.cfg.ID] {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg.Enabled && c.state == StateDegraded && c.sess != nil
}

func (c *clone) snapshot(now time.Time) CloneSnapshot {
	c.mu.RLock()
	state := c.state
	lastErr := c.lastErr
	resolver := c.resolver
	resolverKey := c.resolverKey
	latency := c.latencyMs
	failures := c.failures
	softFailures := c.softFailures
	started := c.startedAt
	c.mu.RUnlock()
	score := c.adaptiveScore()
	var resolverScore int64
	if c.engine != nil && c.engine.resolvers != nil && resolverKey != "" {
		resolverScore = c.engine.resolvers.scoreByKey(resolverKey)
	}

	tx, rx := c.txBytes.Load(), c.rxBytes.Load()
	c.rateMu.Lock()
	if c.lastSample.IsZero() {
		c.lastSample = now
		c.lastTx, c.lastRx = tx, rx
	} else if dt := now.Sub(c.lastSample).Seconds(); dt > 0.05 {
		c.txBps = float64(tx-c.lastTx) / dt
		c.rxBps = float64(rx-c.lastRx) / dt
		c.lastTx, c.lastRx, c.lastSample = tx, rx, now
	}
	if c.txBps < 0 {
		c.txBps = 0
	}
	if c.rxBps < 0 {
		c.rxBps = 0
	}
	txBps, rxBps := c.txBps, c.rxBps
	c.rateMu.Unlock()

	uptime := int64(0)
	if state == StateHealthy && !started.IsZero() {
		uptime = now.Sub(started).Milliseconds()
	}

	return CloneSnapshot{
		ID:            c.cfg.ID,
		Name:          c.cfg.Name,
		ProfileID:     c.cfg.ProfileID,
		Domain:        c.cfg.Domain,
		State:         string(state),
		Enabled:       c.cfg.Enabled,
		Priority:      c.cfg.Priority,
		Weight:        c.cfg.Weight,
		Resolver:      resolver,
		ResolverKey:   resolverKey,
		LatencyMs:     latency,
		TxBytes:       tx,
		RxBytes:       rx,
		TxBps:         txBps,
		RxBps:         rxBps,
		ActiveConns:   c.activeConns.Load(),
		TotalConns:    c.totalConns.Load(),
		Failures:      failures,
		SoftFailures:  softFailures,
		Score:         score,
		ResolverScore: resolverScore,
		LastError:     lastErr,
		UptimeMs:      uptime,
	}
}

func (c *clone) resetStats(now time.Time) {
	c.txBytes.Store(0)
	c.rxBytes.Store(0)
	c.totalConns.Store(0)
	c.rateMu.Lock()
	c.txBps, c.rxBps = 0, 0
	c.lastTx, c.lastRx = 0, 0
	c.lastSample = now
	c.rateMu.Unlock()
}

func (c *clone) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-c.ctx.Done():
		return false
	case <-c.notify:
		return true
	case <-timer.C:
		return true
	}
}

// countingConn attributes bytes to the clone that carries them and keeps the
// active connection gauge accurate.
type countingConn struct {
	net.Conn
	c         *clone
	closeOnce sync.Once
}

func (cc *countingConn) Read(p []byte) (int, error) {
	n, err := cc.Conn.Read(p)
	if n > 0 {
		cc.c.rxBytes.Add(int64(n))
	}
	return n, err
}

func (cc *countingConn) Write(p []byte) (int, error) {
	n, err := cc.Conn.Write(p)
	if n > 0 {
		cc.c.txBytes.Add(int64(n))
	}
	return n, err
}

func (cc *countingConn) Close() error {
	err := cc.Conn.Close()
	cc.closeOnce.Do(func() {
		cc.c.activeConns.Add(-1)
	})
	return err
}

func (cc *countingConn) CloseWrite() error {
	if cw, ok := cc.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
