package core

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// badvpn udpgw protocol (protocol/udpgw_proto.h):
//
//	packetproto: uint16 little-endian payload length
//	payload:     flags(1) | conid(2, little-endian) | address | udp payload
//	address:     4-byte IPv4 + 2-byte port, or 16-byte IPv6 + 2-byte port
const (
	udpgwFlagKeepAlive = 1 << 0
	udpgwFlagRebind    = 1 << 1
	udpgwFlagDNS       = 1 << 2
	udpgwFlagIPv6      = 1 << 3
)

// udpgwManager pins UDP forwarding to one healthy clone at a time and
// re-pins automatically whenever that clone degrades or dies.
type udpgwManager struct {
	eng *Engine

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	ln     net.Listener

	mu          sync.Mutex
	sessions    map[string]*udpgwSession
	pinned      string
	pinnedSince time.Time
	datagrams   int64
	failovers   int64
	lastErr     string
}

func newUDPGWManager(e *Engine) *udpgwManager {
	return &udpgwManager{eng: e, sessions: make(map[string]*udpgwSession)}
}

func (m *udpgwManager) start(parent context.Context) {
	cfg := m.eng.config()
	if !cfg.UdpGwEnabled {
		m.eng.logs.infof("udpgw", "udp gateway disabled by settings")
		return
	}
	if parent == nil {
		return
	}
	m.ctx, m.cancel = context.WithCancel(parent)

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.UdpGwPort))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		m.setErr(err)
		m.eng.logs.warnf("udpgw", "local udpgw bridge on %s unavailable: %v", addr, err)
	} else {
		m.ln = ln
		m.wg.Add(1)
		go m.acceptLoop()
		m.eng.logs.infof("udpgw", "udpgw bridge listening on %s -> pinned clone:%s", addr, cfg.UdpGwRemote)
	}

	m.wg.Add(1)
	go m.maintenanceLoop()
}

func (m *udpgwManager) close() {
	if m.cancel != nil {
		m.cancel()
	}
	if m.ln != nil {
		_ = m.ln.Close()
	}
	m.mu.Lock()
	sessions := make([]*udpgwSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.sessions = make(map[string]*udpgwSession)
	m.pinned = ""
	m.pinnedSince = time.Time{}
	m.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

func (m *udpgwManager) acceptLoop() {
	defer m.wg.Done()
	for {
		conn, err := m.ln.Accept()
		if err != nil {
			if m.ctx != nil && m.ctx.Err() != nil {
				return
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			cfg := m.eng.config()
			_ = tc.SetNoDelay(cfg.TCPNoDelay)
			if cfg.SendBufferKB > 0 {
				_ = tc.SetWriteBuffer(cfg.sendBufferBytes())
			}
			if cfg.RecvBufferKB > 0 {
				_ = tc.SetReadBuffer(cfg.recvBufferBytes())
			}
		}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.proxyLocal(conn)
		}()
	}
}

// proxyLocal makes 127.0.0.1:<udpgwPort> a transparent forwarder to the
// pinned clone's 127.0.0.1:7300 over a direct-tcpip channel.
func (m *udpgwManager) proxyLocal(conn net.Conn) {
	defer conn.Close()
	cfg := m.eng.config()
	timeout := 30 * time.Second
	if seconds := cfg.ConnectTimeoutSec; seconds > 0 {
		timeout = time.Duration(seconds) * time.Second
	}
	tried := map[string]bool{}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		c := m.selectCloneExcluding(tried)
		if c == nil {
			break
		}
		tried[c.cfg.ID] = true
		ctx, cancel := context.WithTimeout(m.ctx, timeout)
		remote, err := c.dialRaw(ctx, cfg.UdpGwRemote)
		cancel()
		if err != nil {
			lastErr = err
			c.noteFailure(err)
			m.setErr(err)
			m.eng.logs.debugf("udpgw", "local bridge dial via %s failed: %v", c.cfg.Name, err)
			continue
		}
		c.markTraffic()
		defer remote.Close()
		pipeConns(conn, remote)
		return
	}
	if lastErr != nil {
		m.setErr(lastErr)
	}
}

func (m *udpgwManager) maintenanceLoop() {
	defer m.wg.Done()
	// Check pin health every 3 s so a degraded tunnel is replaced quickly;
	// keepalives every second tick (6 s) stay well below badvpn's 20 s idle
	// disconnect.
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	ticks := 0
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			ticks++

			m.mu.Lock()
			pinned := m.pinned
			m.mu.Unlock()
			if pinned != "" {
				c := m.eng.cloneByID(pinned)
				if c == nil || !c.usable(nil) {
					m.eng.logs.warnf("udpgw", "pinned clone is degraded or unhealthy; re-pinning UDP")
					repinned := m.pickExcluding(nil)
					if repinned != nil && repinned.cfg.ID != pinned {
						m.eng.logs.infof("udpgw", "UDP re-pinned to %s", repinned.cfg.Name)
					}
				}
			}

			if ticks%2 != 0 {
				continue
			}
			m.mu.Lock()
			sessions := make([]*udpgwSession, 0, len(m.sessions))
			for _, s := range m.sessions {
				sessions = append(sessions, s)
			}
			m.mu.Unlock()

			for _, s := range sessions {
				if err := s.keepAlive(); err != nil {
					s.closeWithError(err)
				}
			}
		}
	}
}

// pick returns the sticky clone, re-pinning only when the current pin is no
// longer healthy.
func (m *udpgwManager) pick() *clone {
	return m.pickExcluding(nil)
}

func (m *udpgwManager) pickExcluding(tried map[string]bool) *clone {
	m.mu.Lock()
	pinnedID := m.pinned
	m.mu.Unlock()

	if pinnedID != "" && (tried == nil || !tried[pinnedID]) {
		if c := m.eng.cloneByID(pinnedID); c != nil && c.usable(nil) {
			return c
		}
	}
	c := m.eng.pickClone(tried)
	if c == nil {
		m.setErr(errors.New("no healthy clone available for UDP"))
		return nil
	}
	m.mu.Lock()
	if m.pinned != c.cfg.ID {
		if m.pinned != "" {
			m.failovers++
			m.eng.logs.warnf("udpgw", "UDP failover -> clone %s", c.cfg.Name)
		} else {
			m.eng.logs.infof("udpgw", "UDP pinned to clone %s", c.cfg.Name)
		}
		m.pinned = c.cfg.ID
		m.pinnedSince = time.Now()
	}
	m.mu.Unlock()
	return c
}

// selectClone keeps flows pinned when sticky UDP is enabled; otherwise each
// datagram is balanced independently by the configured strategy.
func (m *udpgwManager) selectClone() *clone {
	return m.selectCloneExcluding(nil)
}

func (m *udpgwManager) selectCloneExcluding(tried map[string]bool) *clone {
	cfg := m.eng.config()
	if cfg.StickyUDP {
		return m.pickExcluding(tried)
	}
	c := m.eng.pickClone(tried)
	if c == nil {
		m.setErr(errors.New("no healthy clone available for UDP"))
	}
	return c
}

func (m *udpgwManager) session(c *clone) (*udpgwSession, error) {
	m.mu.Lock()
	existing := m.sessions[c.cfg.ID]
	m.mu.Unlock()
	if existing != nil && !existing.closed.Load() {
		return existing, nil
	}

	cfg := m.eng.config()
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	dialTimeout := 25 * time.Second
	if seconds := cfg.ConnectTimeoutSec; seconds > 0 {
		dialTimeout = time.Duration(seconds) * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	conn, err := c.dialRaw(dialCtx, cfg.UdpGwRemote)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("open udpgw channel: %w", err)
	}
	c.markTraffic()
	s := newUDPGWSession(m, c, conn)
	m.mu.Lock()
	m.sessions[c.cfg.ID] = s
	m.mu.Unlock()
	s.start()
	return s, nil
}

func (m *udpgwManager) send(dst *net.UDPAddr, payload []byte, client *net.UDPAddr) error {
	if !m.eng.config().UdpGwEnabled {
		return errors.New("udp gateway is disabled in settings")
	}
	var lastErr error
	tried := map[string]bool{}
	for attempt := 0; attempt < 2; attempt++ {
		c := m.selectCloneExcluding(tried)
		if c == nil {
			break
		}
		tried[c.cfg.ID] = true
		s, err := m.session(c)
		if err != nil {
			lastErr = err
			m.setErr(err)
			c.noteFailure(err)
			continue
		}
		if err := s.send(dst, payload, client); err != nil {
			lastErr = err
			m.setErr(err)
			s.closeWithError(err)
			m.mu.Lock()
			if m.sessions[c.cfg.ID] == s {
				delete(m.sessions, c.cfg.ID)
			}
			m.mu.Unlock()
			c.noteFailure(err)
			continue
		}
		c.txBytes.Add(int64(len(payload)))
		m.mu.Lock()
		m.datagrams++
		m.mu.Unlock()
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("no healthy clone available for UDP")
	}
	return lastErr
}

func (m *udpgwManager) handleReply(cloneID string, src *net.UDPAddr, payload []byte, client *net.UDPAddr) {
	if c := m.eng.cloneByID(cloneID); c != nil {
		c.rxBytes.Add(int64(len(payload)))
	}
	m.eng.deliverUDP(src, payload, client)
}

func (m *udpgwManager) onCloneDown(id string) {
	m.mu.Lock()
	s := m.sessions[id]
	delete(m.sessions, id)
	if m.pinned == id {
		m.pinned = ""
		m.pinnedSince = time.Time{}
	}
	m.mu.Unlock()
	if s != nil {
		s.close()
	}
}

func (m *udpgwManager) resetStats() {
	m.mu.Lock()
	m.datagrams = 0
	m.failovers = 0
	m.mu.Unlock()
}

func (m *udpgwManager) setErr(err error) {
	if err == nil {
		return
	}
	m.mu.Lock()
	m.lastErr = err.Error()
	m.mu.Unlock()
}

func (m *udpgwManager) snapshot() UdpGwSnapshot {
	cfg := m.eng.config()
	m.mu.Lock()
	sessions := len(m.sessions)
	pinned := m.pinned
	pinnedSince := m.pinnedSince
	localAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.UdpGwPort))
	ln := m.ln
	if ln != nil {
		localAddr = ln.Addr().String()
	}
	out := UdpGwSnapshot{
		Enabled:       cfg.UdpGwEnabled,
		PinnedCloneID: pinned,
		Datagrams:     m.datagrams,
		Failovers:     m.failovers,
		ActiveSessions: sessions,
		LocalAddr:     localAddr,
		LastError:     m.lastErr,
	}
	if !pinnedSince.IsZero() {
		out.PinnedSinceMs = pinnedSince.UnixMilli()
	}
	hasListener := ln != nil
	m.mu.Unlock()
	if pinned != "" {
		if c := m.eng.cloneByID(pinned); c != nil {
			out.PinnedCloneName = c.cfg.Name
			out.PinnedCloneState = string(c.stateNow())
		}
	}

	anyHealthy := false
	anyDegraded := false
	for _, c := range m.eng.cloneList() {
		c.mu.RLock()
		state := c.state
		sess := c.sess
		c.mu.RUnlock()
		if sess == nil {
			continue
		}
		if state == StateHealthy {
			anyHealthy = true
		} else if state == StateDegraded {
			anyDegraded = true
		}
	}
	switch {
	case !cfg.UdpGwEnabled:
		out.Health = "disabled"
	case !hasListener:
		out.Health = "unavailable"
	case pinned != "" && out.PinnedCloneState == string(StateHealthy):
		out.Health = "healthy"
	case pinned != "" && out.PinnedCloneState == string(StateDegraded):
		out.Health = "degraded"
	case anyHealthy:
		out.Health = "healthy"
	case anyDegraded:
		out.Health = "degraded"
	default:
		out.Health = "unavailable"
	}
	return out
}

func inactiveUDPGWSnapshot(cfg Config) UdpGwSnapshot {
	health := "unavailable"
	if !cfg.UdpGwEnabled {
		health = "disabled"
	}
	return UdpGwSnapshot{
		Enabled:   cfg.UdpGwEnabled,
		Health:    health,
		LocalAddr: net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.UdpGwPort)),
	}
}

// udpgwSend is used by the SOCKS5 UDP relay. The client address identifies the
// SOCKS UDP association (hev uses one per flow) that owns the datagram.
func (e *Engine) udpgwSend(dst *net.UDPAddr, payload []byte, client *net.UDPAddr) error {
	e.mu.Lock()
	m := e.udpgw
	e.mu.Unlock()
	if m == nil {
		return errors.New("udp gateway is disabled")
	}
	return m.send(dst, payload, client)
}

type udpgwSession struct {
	mgr     *udpgwManager
	cloneID string
	conn    net.Conn

	writeMu sync.Mutex
	mu      sync.Mutex
	conIDs  map[string]uint16
	owners  map[uint16]*net.UDPAddr
	last    *net.UDPAddr
	next    uint16
	closed  atomic.Bool
}

func newUDPGWSession(m *udpgwManager, c *clone, conn net.Conn) *udpgwSession {
	return &udpgwSession{
		mgr:     m,
		cloneID: c.cfg.ID,
		conn:    conn,
		conIDs:  make(map[string]uint16),
		owners:  make(map[uint16]*net.UDPAddr),
		next:    uint16(time.Now().UnixNano() & 0x3fff),
	}
}

func (s *udpgwSession) start() {
	go s.readLoop()
}

// conIDFor allocates a gateway connection per SOCKS UDP association and
// destination. hev opens one association per flow, so keying by client keeps
// each flow on its own remote socket and makes reply routing unambiguous.
func (s *udpgwSession) conIDFor(dst *net.UDPAddr, client *net.UDPAddr) uint16 {
	key := dst.String()
	if client != nil {
		key = client.String() + "|" + key
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.conIDs[key]; ok {
		return id
	}
	if len(s.conIDs) > 512 {
		s.conIDs = make(map[string]uint16)
		s.owners = make(map[uint16]*net.UDPAddr)
	}
	s.next++
	id := s.next
	s.conIDs[key] = id
	return id
}

// remember records which SOCKS UDP association owns a conid. The badvpn reply
// repeats the conid, which is how replies are routed back to the right socket.
func (s *udpgwSession) remember(conID uint16, client *net.UDPAddr) {
	if client == nil {
		return
	}
	cp := *client
	s.mu.Lock()
	s.owners[conID] = &cp
	s.last = &cp
	s.mu.Unlock()
}

func (s *udpgwSession) ownerFor(conID uint16) *net.UDPAddr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if owner, ok := s.owners[conID]; ok {
		return owner
	}
	// A conid can be recycled after a session reset; fall back to the most
	// recent association instead of dropping the reply on the floor.
	return s.last
}

func (s *udpgwSession) send(dst *net.UDPAddr, payload []byte, client *net.UDPAddr) error {
	conID := s.conIDFor(dst, client)
	s.remember(conID, client)
	frame, err := encodeUDPGWFrame(dst, payload, conID, 0)
	if err != nil {
		return err
	}
	return s.writeFrame(frame)
}

func (s *udpgwSession) keepAlive() error {
	frame, err := encodeUDPGWFrame(nil, nil, 0, udpgwFlagKeepAlive)
	if err != nil {
		return err
	}
	return s.writeFrame(frame)
}

func (s *udpgwSession) writeFrame(frame []byte) error {
	if s.closed.Load() {
		return errors.New("udpgw session closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(20 * time.Second))
	if _, err := s.conn.Write(frame); err != nil {
		return err
	}
	return nil
}

func (s *udpgwSession) readLoop() {
	defer func() {
		s.closed.Store(true)
		_ = s.conn.Close()
		s.mgr.mu.Lock()
		if s.mgr.sessions[s.cloneID] == s {
			delete(s.mgr.sessions, s.cloneID)
		}
		s.mgr.mu.Unlock()
	}()

	header := make([]byte, 2)
	for {
		if _, err := io.ReadFull(s.conn, header); err != nil {
			return
		}
		n := int(binary.LittleEndian.Uint16(header))
		if n < 3 || n > 65535 {
			return
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(s.conn, payload); err != nil {
			return
		}
		flags := payload[0]
		if flags&udpgwFlagKeepAlive != 0 {
			continue
		}
		// The gateway echoes the conid so a reply can be mapped back to the
		// SOCKS UDP association that created the flow.
		conID := binary.LittleEndian.Uint16(payload[1:3])
		off := 3
		var dst *net.UDPAddr
		if flags&udpgwFlagIPv6 != 0 {
			if len(payload) < off+18 {
				continue
			}
			ip := net.IP(append([]byte(nil), payload[off:off+16]...))
			port := int(binary.BigEndian.Uint16(payload[off+16 : off+18]))
			dst = &net.UDPAddr{IP: ip, Port: port}
			off += 18
		} else {
			if len(payload) < off+6 {
				continue
			}
			ip := net.IP(append([]byte(nil), payload[off:off+4]...))
			port := int(binary.BigEndian.Uint16(payload[off+4 : off+6]))
			dst = &net.UDPAddr{IP: ip, Port: port}
			off += 6
		}
		if off > len(payload) || dst == nil {
			continue
		}
		data := make([]byte, len(payload)-off)
		copy(data, payload[off:])
		s.mgr.handleReply(s.cloneID, dst, data, s.ownerFor(conID))
	}
}

func (s *udpgwSession) closeWithError(err error) {
	if err == nil {
		err = errors.New("udpgw session closed")
	}
	if s.closed.Swap(true) {
		return
	}
	s.mgr.setErr(err)
	s.mgr.eng.logs.debugf("udpgw", "session for clone %s closed: %v", s.cloneID, err)
	if c := s.mgr.eng.cloneByID(s.cloneID); c != nil {
		c.noteFailure(err)
	}
	_ = s.conn.Close()
}

func (s *udpgwSession) close() {
	if s.closed.Swap(true) {
		return
	}
	_ = s.conn.Close()
}

func encodeUDPGWFrame(dst *net.UDPAddr, payload []byte, conID uint16, flags byte) ([]byte, error) {
	if len(payload) > 60000 {
		return nil, errors.New("udp payload too large")
	}
	addr := make([]byte, 0, 18)
	if dst != nil {
		if ip4 := dst.IP.To4(); ip4 != nil {
			addr = append(addr, ip4...)
			port := make([]byte, 2)
			binary.BigEndian.PutUint16(port, uint16(dst.Port))
			addr = append(addr, port...)
		} else {
			ip16 := dst.IP.To16()
			if ip16 == nil {
				return nil, errors.New("invalid destination ip")
			}
			addr = append(addr, ip16...)
			port := make([]byte, 2)
			binary.BigEndian.PutUint16(port, uint16(dst.Port))
			addr = append(addr, port...)
			flags |= udpgwFlagIPv6
		}
	}
	total := 3 + len(addr) + len(payload)
	if total > 65535 {
		return nil, errors.New("udpgw frame too large")
	}
	frame := make([]byte, 2+total)
	binary.LittleEndian.PutUint16(frame[0:2], uint16(total))
	frame[2] = flags
	binary.LittleEndian.PutUint16(frame[3:5], conID)
	copy(frame[5:], addr)
	copy(frame[5+len(addr):], payload)
	return frame, nil
}
