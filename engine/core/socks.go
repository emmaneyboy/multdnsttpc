package core

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

const (
	socks5Version    = 0x05
	socksAuthNone    = 0x00
	socksAuthUserPass = 0x02
	socksCmdConnect  = 0x01
	socksCmdUDPAsso  = 0x03
	socksAtypIPv4   = 0x01
	socksAtypDomain = 0x03
	socksAtypIPv6   = 0x04

	socksRepSuccess       = 0x00
	socksRepGeneralFail   = 0x01
	socksRepHostUnreach   = 0x04
	socksRepConnRefused   = 0x05
	socksRepCmdNotSupport = 0x07

	// Handshake and direct-tcpip setup budgets. The connect budget stays
	// below hev's connect-timeout (25 s) so a client never waits for a reply
	// that can no longer be delivered.
	socksHandshakeTimeout = 20 * time.Second
	socksConnectTimeout   = 20 * time.Second

	// Grace period that keeps half-closed streams readable before both sides
	// are torn down. A long tail here pins worker slots on busy sites.
	pipeHalfCloseGrace = 2 * time.Second
)

// socksServer is the local balancer that SOCKS clients and tun2socks connect
// to. It exposes both CONNECT (TCP) and UDP ASSOCIATE (UDP over the pinned
// udpgw clone). It binds loopback unless LAN sharing (Hotshare) is enabled.
type socksServer struct {
	eng     *Engine
	ln      net.Listener
	udpConn *net.UDPConn
	sem     chan struct{}

	authEnabled bool
	authUser    string
	authPass    string

	ctx       context.Context
	wg        sync.WaitGroup
	closeOnce sync.Once
}

func newSocksServer(e *Engine) (*socksServer, error) {
	cfg := e.config()
	host := cfg.effectiveSocksHost()
	port := cfg.effectiveSocksPort()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	udpIP := net.ParseIP(host)
	if udpIP == nil {
		udpIP = net.IPv4(127, 0, 0, 1)
	}
	udpConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: udpIP})
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	if cfg.RecvBufferKB > 0 {
		_ = udpConn.SetReadBuffer(cfg.recvBufferBytes())
	}
	if cfg.SendBufferKB > 0 {
		_ = udpConn.SetWriteBuffer(cfg.sendBufferBytes())
	}
	max := cfg.MaxConns
	if max <= 0 {
		max = 256
	}
	authEnabled, authUser, authPass := cfg.effectiveShareAuth()
	return &socksServer{
		eng:         e,
		ln:          ln,
		udpConn:     udpConn,
		sem:         make(chan struct{}, max),
		authEnabled: authEnabled,
		authUser:    authUser,
		authPass:    authPass,
	}, nil
}

func (s *socksServer) addr() string {
	if s == nil || s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

func (s *socksServer) start(ctx context.Context) {
	s.ctx = ctx
	s.wg.Add(2)
	go s.acceptLoop()
	go s.udpLoop()
	authLabel := "none"
	if s.authEnabled {
		authLabel = ShareAuthUserPass
	}
	s.eng.logs.infof("socks", "socks5 balancer listening on %s (udp relay %s, auth=%s)", s.ln.Addr(), s.udpConn.LocalAddr(), authLabel)
}

func (s *socksServer) close() {
	s.closeOnce.Do(func() {
		if s.ln != nil {
			_ = s.ln.Close()
		}
		if s.udpConn != nil {
			_ = s.udpConn.Close()
		}
	})
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
	}
}

func (s *socksServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if s.ctx != nil && s.ctx.Err() != nil {
				return
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			cfg := s.eng.config()
			_ = tc.SetNoDelay(cfg.TCPNoDelay)
			if cfg.SendBufferKB > 0 {
				_ = tc.SetWriteBuffer(cfg.sendBufferBytes())
			}
			if cfg.RecvBufferKB > 0 {
				_ = tc.SetReadBuffer(cfg.recvBufferBytes())
			}
		}
		// Acquire the worker slot off the accept path: blocking here would
		// stall the listener and, with it, every new SOCKS handshake while
		// the pool is saturated.
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			select {
			case s.sem <- struct{}{}:
			case <-s.ctx.Done():
				_ = conn.Close()
				return
			}
			defer func() { <-s.sem }()
			s.handleConn(conn)
		}()
	}
}

func (s *socksServer) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(socksHandshakeTimeout))
	if err := s.handshake(conn); err != nil {
		s.eng.logs.debugf("socks", "client handshake failed: %v", err)
		return
	}
	_ = conn.SetDeadline(time.Time{})
}

func (s *socksServer) handshake(conn net.Conn) error {
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return err
	}
	if head[0] != socks5Version {
		return fmt.Errorf("unsupported socks version 0x%02x", head[0])
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return err
	}
	offeredNoAuth := false
	offeredUserPass := false
	for _, m := range methods {
		switch m {
		case socksAuthNone:
			offeredNoAuth = true
		case socksAuthUserPass:
			offeredUserPass = true
		}
	}
	if s.authEnabled {
		if offeredUserPass {
			if _, err := conn.Write([]byte{socks5Version, socksAuthUserPass}); err != nil {
				return err
			}
			if err := s.authenticate(conn); err != nil {
				return err
			}
		} else if offeredNoAuth && isLoopbackPeer(conn) {
			// Loopback callers such as tun2socks or local apps that do not
			// offer user/pass stay usable when Hotshare auth is enabled.
			// Explicit credentials (offered above) are still validated, and
			// non-loopback clients must always authenticate.
			if _, err := conn.Write([]byte{socks5Version, socksAuthNone}); err != nil {
				return err
			}
		} else {
			_, _ = conn.Write([]byte{socks5Version, 0xff})
			return errors.New("client did not offer username/password auth")
		}
	} else {
		if !offeredNoAuth {
			_, _ = conn.Write([]byte{socks5Version, 0xff})
			return errors.New("client did not offer no-auth")
		}
		if _, err := conn.Write([]byte{socks5Version, socksAuthNone}); err != nil {
			return err
		}
	}

	req, err := readSocksRequest(conn)
	if err != nil {
		return err
	}
	switch req.cmd {
	case socksCmdConnect:
		return s.handleConnect(conn, req.host, req.port)
	case socksCmdUDPAsso:
		return s.handleUDPAssociate(conn)
	default:
		_ = writeSocksReply(conn, socksRepCmdNotSupport, nil, 0)
		return fmt.Errorf("unsupported socks command 0x%02x", req.cmd)
	}
}

type socksRequest struct {
	cmd  byte
	host string
	port int
}

// authenticate implements RFC 1929 username/password subnegotiation. The
// credentials are compared with constant-time hashes and never logged.
func (s *socksServer) authenticate(conn net.Conn) error {
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return err
	}
	if head[0] != 0x01 {
		_, _ = conn.Write([]byte{0x01, 0x01})
		return errors.New("unsupported socks auth version")
	}
	user := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, user); err != nil {
		return err
	}
	plen := make([]byte, 1)
	if _, err := io.ReadFull(conn, plen); err != nil {
		return err
	}
	pass := make([]byte, int(plen[0]))
	if _, err := io.ReadFull(conn, pass); err != nil {
		return err
	}
	if constantTimeEqual(string(user), s.authUser) && constantTimeEqual(string(pass), s.authPass) {
		if _, err := conn.Write([]byte{0x01, 0x00}); err != nil {
			return err
		}
		return nil
	}
	_, _ = conn.Write([]byte{0x01, 0x01})
	return errors.New("invalid socks credentials")
}

func constantTimeEqual(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

func isLoopbackPeer(conn net.Conn) bool {
	if conn == nil {
		return false
	}
	ra := conn.RemoteAddr()
	if ra == nil {
		return false
	}
	if tcp, ok := ra.(*net.TCPAddr); ok && tcp.IP != nil {
		return tcp.IP.IsLoopback()
	}
	host, _, err := net.SplitHostPort(ra.String())
	if err != nil {
		host = ra.String()
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func readSocksRequest(r io.Reader) (socksRequest, error) {
	var req socksRequest
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return req, err
	}
	if hdr[0] != socks5Version {
		return req, errors.New("bad request version")
	}
	req.cmd = hdr[1]
	switch hdr[3] {
	case socksAtypIPv4:
		buf := make([]byte, 4)
		if _, err := io.ReadFull(r, buf); err != nil {
			return req, err
		}
		req.host = net.IP(buf).String()
	case socksAtypIPv6:
		buf := make([]byte, 16)
		if _, err := io.ReadFull(r, buf); err != nil {
			return req, err
		}
		req.host = net.IP(buf).String()
	case socksAtypDomain:
		l := make([]byte, 1)
		if _, err := io.ReadFull(r, l); err != nil {
			return req, err
		}
		buf := make([]byte, int(l[0]))
		if _, err := io.ReadFull(r, buf); err != nil {
			return req, err
		}
		req.host = string(buf)
	default:
		return req, errors.New("unsupported address type")
	}
	p := make([]byte, 2)
	if _, err := io.ReadFull(r, p); err != nil {
		return req, err
	}
	req.port = int(binary.BigEndian.Uint16(p))
	return req, nil
}

func writeSocksReply(w io.Writer, rep byte, ip net.IP, port int) error {
	buf := make([]byte, 0, 22)
	buf = append(buf, socks5Version, rep, 0x00)
	if ip4 := ip.To4(); ip4 != nil {
		buf = append(buf, socksAtypIPv4)
		buf = append(buf, ip4...)
	} else if ip16 := ip.To16(); ip16 != nil {
		buf = append(buf, socksAtypIPv6)
		buf = append(buf, ip16...)
	} else {
		buf = append(buf, socksAtypIPv4, 0, 0, 0, 0)
	}
	buf = append(buf, byte(port>>8), byte(port))
	_, err := w.Write(buf)
	return err
}

func (s *socksServer) handleConnect(conn net.Conn, host string, port int) error {
	target := net.JoinHostPort(host, strconv.Itoa(port))
	// Negotiation is already done; the dial may legitimately take longer than
	// the handshake budget on a DNS tunnel, so clear the deadline first.
	_ = conn.SetDeadline(time.Time{})
	timeout := socksConnectTimeout
	if seconds := s.eng.config().ConnectTimeoutSec; seconds > 0 {
		timeout = time.Duration(seconds) * time.Second
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()

	upstream, _, err := s.eng.dialViaAny(ctx, target)
	if err != nil {
		_ = writeSocksReply(conn, socksRepHostUnreach, nil, 0)
		s.eng.logs.warnf("socks", "connect %s failed: %v", target, err)
		return nil
	}
	defer upstream.Close()

	if err := writeSocksReply(conn, socksRepSuccess, nil, 0); err != nil {
		return err
	}
	// Long-lived streams must not inherit the negotiation deadline.
	_ = conn.SetDeadline(time.Time{})
	pipeConns(conn, upstream)
	return nil
}

func (s *socksServer) handleUDPAssociate(conn net.Conn) error {
	local, ok := s.udpConn.LocalAddr().(*net.UDPAddr)
	if !ok {
		_ = writeSocksReply(conn, socksRepGeneralFail, nil, 0)
		return errors.New("udp relay has no local address")
	}
	ip := local.IP
	if ip == nil || ip.IsUnspecified() {
		// A LAN share binds the UDP relay to 0.0.0.0; tell the client to send
		// datagrams to the local address of the TCP control connection.
		if tcpAddr, ok := conn.LocalAddr().(*net.TCPAddr); ok && tcpAddr.IP != nil && !tcpAddr.IP.IsUnspecified() {
			ip = tcpAddr.IP
		} else {
			ip = net.IPv4(127, 0, 0, 1)
		}
	}
	// Drop the negotiation deadline before replying: the association lives as
	// long as the TCP control connection.
	_ = conn.SetDeadline(time.Time{})
	if err := writeSocksReply(conn, socksRepSuccess, ip, local.Port); err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, conn)
	return nil
}

func (s *socksServer) udpLoop() {
	defer s.wg.Done()
	buf := make([]byte, 65535)
	for {
		n, src, err := s.udpConn.ReadFromUDP(buf)
		if err != nil {
			if s.ctx != nil && s.ctx.Err() != nil {
				return
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if n <= 0 {
			continue
		}
		packet := make([]byte, n)
		copy(packet, buf[:n])
		s.handleUDPPacket(packet, src)
	}
}

func (s *socksServer) handleUDPPacket(packet []byte, client *net.UDPAddr) {
	parsed, err := parseSocksUDPDatagram(packet)
	if err != nil {
		s.eng.logs.debugf("socks", "bad udp datagram: %v", err)
		return
	}
	ip := parsed.ip
	if ip == nil {
		if s.eng.config().MappedDns {
			// With hev's mapped DNS the SOCKS layer receives hostnames for UDP
			// flows (QUIC, games). Resolving them here would loop back into
			// the VPN resolver and hand out fake addresses, so drop the
			// datagram; affected apps fall back to TCP.
			s.eng.logs.debugf("socks", "udp to %s dropped: mapped dns is active", parsed.host)
			return
		}
		ctx, cancel := context.WithTimeout(s.ctx, 6*time.Second)
		ips, lerr := lookupHost(ctx, s.eng.udpResolver(), parsed.host)
		cancel()
		if lerr != nil {
			s.eng.logs.debugf("socks", "udp resolve %s failed: %v", parsed.host, lerr)
			return
		}
		ip = ips[0]
	}
	dst := &net.UDPAddr{IP: ip, Port: parsed.port}
	if err := s.eng.udpgwSend(dst, parsed.payload, client); err != nil {
		s.eng.logs.debugf("socks", "udp %s failed: %v", dst.String(), err)
	}
}

// deliverUDP wraps a gateway reply and routes it to the SOCKS client that
// owns the flow. hev keeps one UDP association per flow, so the reply must go
// back to that exact socket, never to "the last client that sent something".
func (s *socksServer) deliverUDP(src *net.UDPAddr, payload []byte, client *net.UDPAddr) {
	if client == nil {
		s.eng.logs.debugf("socks", "udp reply from %s dropped: no owner", src.String())
		return
	}
	packet := buildSocksUDPDatagram(src, payload)
	if _, err := s.udpConn.WriteToUDP(packet, client); err != nil {
		s.eng.logs.debugf("socks", "udp reply to client failed: %v", err)
	}
}

type socksUDPDatagram struct {
	host    string
	ip      net.IP
	port    int
	payload []byte
}

func parseSocksUDPDatagram(packet []byte) (socksUDPDatagram, error) {
	var out socksUDPDatagram
	if len(packet) < 4 {
		return out, errors.New("short datagram")
	}
	if packet[0] != 0 || packet[1] != 0 {
		return out, errors.New("invalid reserved bytes")
	}
	if packet[2] != 0 {
		return out, errors.New("fragmented datagrams are not supported")
	}
	off := 3
	switch packet[off] {
	case socksAtypIPv4:
		off++
		if len(packet) < off+6 {
			return out, errors.New("short ipv4 address")
		}
		out.ip = net.IP(append([]byte(nil), packet[off:off+4]...))
		off += 4
	case socksAtypIPv6:
		off++
		if len(packet) < off+18 {
			return out, errors.New("short ipv6 address")
		}
		out.ip = net.IP(append([]byte(nil), packet[off:off+16]...))
		off += 16
	case socksAtypDomain:
		off++
		if len(packet) < off+1 {
			return out, errors.New("short domain length")
		}
		n := int(packet[off])
		off++
		if len(packet) < off+n+2 {
			return out, errors.New("short domain")
		}
		out.host = string(packet[off : off+n])
		off += n
	default:
		return out, errors.New("unsupported address type")
	}
	out.port = int(binary.BigEndian.Uint16(packet[off : off+2]))
	off += 2
	out.payload = packet[off:]
	return out, nil
}

func buildSocksUDPDatagram(dst *net.UDPAddr, payload []byte) []byte {
	buf := make([]byte, 0, len(payload)+22)
	buf = append(buf, 0, 0, 0)
	if ip4 := dst.IP.To4(); ip4 != nil {
		buf = append(buf, socksAtypIPv4)
		buf = append(buf, ip4...)
	} else if ip16 := dst.IP.To16(); ip16 != nil {
		buf = append(buf, socksAtypIPv6)
		buf = append(buf, ip16...)
	} else {
		buf = append(buf, socksAtypIPv4, 0, 0, 0, 0)
	}
	buf = append(buf, byte(dst.Port>>8), byte(dst.Port))
	buf = append(buf, payload...)
	return buf
}

// pipeConns copies in both directions and always unblocks both sides when
// either direction ends, avoiding leaked goroutines and descriptors. A short
// grace period preserves half-close semantics for request/response protocols.
func pipeConns(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(b, a)
		if cw, ok := b.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(a, b)
		if cw, ok := a.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	select {
	case <-done:
	case <-time.After(pipeHalfCloseGrace):
	}
	_ = a.Close()
	_ = b.Close()
}
