package dnsttclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	utls "github.com/refraction-networking/utls"
	"github.com/xtaci/kcp-go/v5"
	"github.com/xtaci/smux"
	"www.bamsoftware.com/git/dnstt.git/dns"
	dnsttnoise "www.bamsoftware.com/git/dnstt.git/noise"
	"www.bamsoftware.com/git/dnstt.git/turbotunnel"
)

const (
	// idleTimeout matches upstream dnstt-client: smux closes a stream after
	// this much time without receiving data.
	idleTimeout = 2 * time.Minute

	// handshakeTimeout bounds the Noise handshake. KCP itself retransmits, so
	// without this a dead resolver could keep a clone in Connecting forever.
	handshakeTimeout = 45 * time.Second

	// DefaultUTLSDistribution is the fingerprint distribution used by
	// dnstt-client when -utls is not specified.
	DefaultUTLSDistribution = "4*random,3*Firefox_120,1*Firefox_105,3*Chrome_120,1*Chrome_102,1*iOS_14,1*iOS_13"
)

// Options describes one dnstt tunnel endpoint. The caller builds a fresh
// Options for every clone reconnect; the resolver is rotated by the caller.
type Options struct {
	// Domain is the root of the DNS zone reserved for the tunnel, e.g.
	// "t.example.com".
	Domain string

	// PublicKey is the server's Noise public key as 64 hex characters. A
	// leading "0x" is tolerated.
	PublicKey string

	// ResolverType is "udp", "dot" or "doh".
	ResolverType string

	// ResolverAddr is host:port for udp/dot and the full URL for doh.
	ResolverAddr string

	// UTLS selects the TLS fingerprint distribution for DoH/DoT. "default"
	// or an empty string uses DefaultUTLSDistribution, "none" uses the
	// standard Go TLS stack, and any other value is parsed by the upstream
	// weighted-list syntax (for example "3*Firefox,1*Chrome").
	UTLS string

	// Control is VpnService.protect for every outbound socket.
	Control func(network, address string, c syscall.RawConn) error

	// Resolver resolves resolver host names and DoH hosts. When nil, the Go
	// default resolver is used. The Android caller leaves it nil because the
	// app package is excluded from the VPN; outbound tunnel sockets are still
	// protected through Control.
	Resolver *net.Resolver

	// Logf receives transport logs. Optional.
	Logf LogFunc

	// SendBufferBytes / RecvBufferBytes tune the smux stream window, the KCP
	// window and the underlying socket buffers. Zero keeps the engine
	// defaults.
	SendBufferBytes int
	RecvBufferBytes int

	// TCPNoDelay disables Nagle on DoT/DoH sockets.
	TCPNoDelay bool

	// KCPNoDelay selects the low-latency KCP profile (fast retransmit) instead
	// of the upstream compatibility profile.
	KCPNoDelay bool

	// ConnectTimeout bounds the Noise handshake and therefore the whole dial.
	ConnectTimeout time.Duration

	// DNSPollInterval / DNSMaxPollInterval tune the idle downstream polling
	// schedule. Zero keeps the upstream values.
	DNSPollInterval    time.Duration
	DNSMaxPollInterval time.Duration
}

// Tunnel is one live dnstt KCP/Noise/smux session.
type Tunnel struct {
	sess *smux.Session
	conn *kcp.UDPSession
	dns  *DNSPacketConn

	closeMu  sync.Mutex
	closed   bool
	closeErr error
}

// dnsNameCapacity returns the number of bytes remaining for encoded data after
// including domain in a DNS name.
func dnsNameCapacity(domain dns.Name) int {
	// Names must be 255 octets or shorter in total length.
	// https://tools.ietf.org/html/rfc1035#section-2.3.4
	capacity := 255
	// Subtract the length of the null terminator.
	capacity -= 1
	for _, label := range domain {
		// Subtract the length of the label and the length octet.
		capacity -= len(label) + 1
	}
	// Each label may be up to 63 bytes long and requires 64 bytes to
	// encode.
	capacity = capacity * 63 / 64
	// Base32 expands every 5 bytes to 8.
	capacity = capacity * 5 / 8
	return capacity
}

// Dial brings up a dnstt tunnel through the selected resolver. It returns after
// the Noise handshake and the smux session are ready.
func Dial(ctx context.Context, opts Options) (*Tunnel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	domain, err := dns.ParseName(strings.TrimSuffix(strings.TrimSpace(opts.Domain), "."))
	if err != nil {
		return nil, fmt.Errorf("invalid tunnel domain: %w", err)
	}
	pubkeyHex := strings.TrimSpace(opts.PublicKey)
	pubkeyHex = strings.TrimPrefix(pubkeyHex, "0x")
	pubkeyHex = strings.TrimPrefix(pubkeyHex, "0X")
	pubkey, err := dnsttnoise.DecodeKey(pubkeyHex)
	if err != nil {
		return nil, fmt.Errorf("invalid public key: %w", err)
	}
	fingerprint, err := resolveUTLS(opts.UTLS)
	if err != nil {
		return nil, fmt.Errorf("utls: %w", err)
	}

	control := chainSocketControl(opts.Control, opts)
	dialer := &net.Dialer{Control: control}
	if opts.Resolver != nil {
		dialer.Resolver = opts.Resolver
	}

	var (
		transport  net.PacketConn
		remoteAddr net.Addr
	)

	switch strings.ToLower(strings.TrimSpace(opts.ResolverType)) {
	case "udp":
		addr, err := resolveUDPAddr(ctx, opts.Resolver, opts.ResolverAddr)
		if err != nil {
			return nil, err
		}
		var lc net.ListenConfig
		lc.Control = control
		pc, err := lc.ListenPacket(ctx, "udp", ":0")
		if err != nil {
			return nil, fmt.Errorf("open udp resolver socket: %w", err)
		}
		tuneUDPBuffers(pc, opts)
		transport = pc
		remoteAddr = addr

	case "dot":
		dialTLS := func(ctx context.Context, network, addr string) (net.Conn, error) {
			if fingerprint == nil {
				d := &tls.Dialer{NetDialer: dialer}
				return d.DialContext(ctx, network, addr)
			}
			return utlsDialContext(ctx, network, addr, nil, fingerprint, dialer)
		}
		pc, err := NewTLSPacketConn(ctx, opts.ResolverAddr, dialTLS, opts.Logf)
		if err != nil {
			return nil, fmt.Errorf("dot %s: %w", opts.ResolverAddr, err)
		}
		transport = pc
		remoteAddr = turbotunnel.DummyAddr{}

	case "doh":
		var rt http.RoundTripper
		if fingerprint == nil {
			tr := http.DefaultTransport.(*http.Transport).Clone()
			tr.Proxy = nil // match dnstt-client: no environment proxy
			tr.DialContext = dialer.DialContext
			rt = tr
		} else {
			rt = NewUTLSRoundTripper(nil, fingerprint, dialer)
		}
		pc, err := NewHTTPPacketConn(ctx, rt, opts.ResolverAddr, 32, opts.Logf)
		if err != nil {
			return nil, fmt.Errorf("doh %s: %w", opts.ResolverAddr, err)
		}
		transport = pc
		remoteAddr = turbotunnel.DummyAddr{}

	default:
		return nil, fmt.Errorf("unsupported resolver type %q", opts.ResolverType)
	}

	dnsConn := NewDNSPacketConn(transport, remoteAddr, domain, opts.Logf, opts.DNSPollInterval, opts.DNSMaxPollInterval)

	mtu := dnsNameCapacity(domain) - 8 - 1 - numPadding - 1 // clientid + padding length prefix + padding + data length prefix
	if mtu < 80 {
		_ = dnsConn.Close()
		return nil, fmt.Errorf("domain %s leaves only %d bytes for tunnel payload", domain, mtu)
	}

	conn, err := kcp.NewConn2(remoteAddr, nil, 0, 0, dnsConn)
	if err != nil {
		_ = dnsConn.Close()
		return nil, fmt.Errorf("kcp session: %w", err)
	}
	// Permit coalescing the payloads of consecutive sends.
	conn.SetStreamMode(true)
	// Disable the dynamic congestion window (limit only by the maximum of
	// local and remote static windows).
	if opts.KCPNoDelay {
		// Low-latency profile: flush every 10 ms and retransmit after two
		// missed ACKs. This recovers much faster on lossy mobile links.
		conn.SetNoDelay(1, 10, 2, 1)
	} else {
		// Upstream dnstt compatibility profile.
		conn.SetNoDelay(0, 0, 0, 1)
	}
	sndWindow, rcvWindow := kcpWindow(opts.SendBufferBytes), kcpWindow(opts.RecvBufferBytes)
	conn.SetWindowSize(sndWindow, rcvWindow)
	if ok := conn.SetMtu(mtu); !ok {
		_ = conn.Close()
		_ = dnsConn.Close()
		return nil, fmt.Errorf("kcp rejected MTU %d", mtu)
	}
	connectTimeout := opts.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = handshakeTimeout
	}
	_ = conn.SetDeadline(time.Now().Add(connectTimeout))

	handshakeDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-handshakeDone:
		}
	}()

	emit(opts.Logf, "debug", "dnstt session via %s %s, effective MTU %d", opts.ResolverType, opts.ResolverAddr, mtu)

	// Put a Noise channel on top of the KCP conn.
	rw, err := dnsttnoise.NewClient(conn, pubkey)
	if err != nil {
		close(handshakeDone)
		_ = conn.Close()
		_ = dnsConn.Close()
		return nil, fmt.Errorf("noise handshake: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})

	// Start a smux session on the Noise channel.
	smuxConfig := smux.DefaultConfig()
	smuxConfig.Version = 2
	smuxConfig.KeepAliveTimeout = idleTimeout
	sendBuffer, recvBuffer := smuxBuffers(opts.SendBufferBytes, opts.RecvBufferBytes)
	smuxConfig.MaxStreamBuffer = sendBuffer
	smuxConfig.MaxReceiveBuffer = recvBuffer
	sess, err := smux.Client(rw, smuxConfig)
	close(handshakeDone)
	if err != nil {
		_ = rw.Close()
		_ = conn.Close()
		_ = dnsConn.Close()
		return nil, fmt.Errorf("smux session: %w", err)
	}
	if ctx.Err() != nil {
		_ = sess.Close()
		_ = conn.Close()
		_ = dnsConn.Close()
		return nil, ctx.Err()
	}

	return &Tunnel{sess: sess, conn: conn, dns: dnsConn}, nil
}

// OpenStream opens a new smux stream inside the tunnel. The SSH client uses one
// stream as its transport; SOCKS and UDPGW then multiplex SSH channels.
func (t *Tunnel) OpenStream() (net.Conn, error) {
	if t == nil || t.sess == nil {
		return nil, errors.New("tunnel is not connected")
	}
	return t.sess.OpenStream()
}

// Close tears down the smux session, KCP session and resolver transport. It is
// safe to call more than once.
func (t *Tunnel) Close() error {
	if t == nil {
		return nil
	}
	t.closeMu.Lock()
	defer t.closeMu.Unlock()
	if t.closed {
		return t.closeErr
	}
	t.closed = true
	if t.sess != nil {
		t.closeErr = t.sess.Close()
	}
	if t.conn != nil {
		if err := t.conn.Close(); err != nil && t.closeErr == nil {
			t.closeErr = err
		}
	}
	if t.dns != nil {
		if err := t.dns.Close(); err != nil && t.closeErr == nil {
			t.closeErr = err
		}
	}
	return t.closeErr
}

func resolveUTLS(spec string) (id *utls.ClientHelloID, err error) {
	defer func() {
		if r := recover(); r != nil {
			id, err = nil, fmt.Errorf("invalid uTLS distribution: %v", r)
		}
	}()
	switch strings.ToLower(strings.TrimSpace(spec)) {
	case "", "default":
		spec = DefaultUTLSDistribution
	case "none", "off", "disabled":
		return nil, nil
	}
	return sampleUTLSDistribution(spec)
}

// chainSocketControl composes the VpnService protect callback with optional
// TCP_NODELAY and send/receive buffer tuning. Options are applied at socket
// creation so they also cover uTLS, DoT and HTTP/2 sockets.
func chainSocketControl(base func(network, address string, c syscall.RawConn) error, opts Options) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		if base != nil {
			if err := base(network, address, c); err != nil {
				return err
			}
		}
		if c == nil {
			return nil
		}
		return c.Control(func(fd uintptr) {
			applySocketOptions(fd, network, opts)
		})
	}
}

func tuneUDPBuffers(pc net.PacketConn, opts Options) {
	type bufferSetter interface {
		SetReadBuffer(int) error
		SetWriteBuffer(int) error
	}
	if conn, ok := pc.(bufferSetter); ok {
		if opts.RecvBufferBytes > 0 {
			_ = conn.SetReadBuffer(opts.RecvBufferBytes)
		}
		if opts.SendBufferBytes > 0 {
			_ = conn.SetWriteBuffer(opts.SendBufferBytes)
		}
	}
}

// kcpWindow converts a buffer budget into KCP segments. KCP only needs enough
// segments to cover the bandwidth-delay product of a DNS tunnel.
func kcpWindow(bytes int) int {
	window := turbotunnel.QueueSize / 2
	if bytes > 0 {
		window = bytes / 8192
	}
	if window < turbotunnel.QueueSize/2 {
		window = turbotunnel.QueueSize / 2
	}
	if window > 512 {
		window = 512
	}
	return window
}

func smuxBuffers(sendBytes, recvBytes int) (int, int) {
	send := sendBytes
	if send <= 0 {
		send = 1 * 1024 * 1024
	}
	if send < 16*1024 {
		send = 16 * 1024
	}
	recv := recvBytes
	if recv <= 0 {
		recv = 4 * 1024 * 1024
	}
	if recv < send {
		recv = send
	}
	if recv > 32*1024*1024 {
		recv = 32 * 1024 * 1024
	}
	if send > recv {
		send = recv
	}
	return send, recv
}

func resolveUDPAddr(ctx context.Context, r *net.Resolver, raw string) (*net.UDPAddr, error) {
	host, portString, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("resolver address %q: %w", raw, err)
	}
	port, err := strconv.Atoi(portString)
	if err != nil {
		port, err = net.LookupPort("udp", portString)
	}
	if err != nil {
		return nil, fmt.Errorf("resolver port %q: %w", portString, err)
	}
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("resolver port %d is out of range", port)
	}
	if ip := net.ParseIP(host); ip != nil {
		return &net.UDPAddr{IP: ip, Port: port}, nil
	}
	if r == nil {
		r = net.DefaultResolver
	}
	addrs, err := r.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve resolver host %q: %w", host, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("resolver host %q has no addresses", host)
	}
	ip := addrs[0].IP
	for _, a := range addrs {
		if a.IP.To4() != nil {
			ip = a.IP
			break
		}
	}
	return &net.UDPAddr{IP: ip, Port: port}, nil
}
