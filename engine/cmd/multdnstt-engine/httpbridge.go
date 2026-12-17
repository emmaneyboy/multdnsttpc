package main

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type httpBridgeOptions struct {
	BindHost    string
	Port        int
	SocksPort   int
	AuthEnabled bool
	AuthUser    string
	AuthPass    string
}

// httpSocksBridge is an HTTP proxy (plain HTTP + CONNECT) that forwards every
// request to the engine's SOCKS5 balancer. It binds 127.0.0.1 unless Hotshare
// exposes it on a LAN interface; even when exposed it always dials SOCKS over
// loopback. Optional Basic proxy auth is enforced only when configured for an
// enabled share.
type httpSocksBridge struct {
	ln        net.Listener
	socksAddr string
	port      int
	bindHost  string
	socksPort int

	authEnabled bool
	authUser    string
	authPass    string

	wg        sync.WaitGroup
	closeOnce sync.Once
}

// startHTTPBridge keeps the loopback-only, no-auth behaviour used by the
// default system-proxy mode (and by the existing unit tests).
func startHTTPBridge(socksPort int) (*httpSocksBridge, error) {
	if socksPort <= 0 || socksPort >= 65535 {
		return nil, fmt.Errorf("invalid socks port %d", socksPort)
	}
	return startHTTPBridgeWithOptions(httpBridgeOptions{
		BindHost:  "127.0.0.1",
		Port:      socksPort + 1,
		SocksPort: socksPort,
	})
}

func startHTTPBridgeWithOptions(opts httpBridgeOptions) (*httpSocksBridge, error) {
	if opts.SocksPort <= 0 || opts.SocksPort > 65535 {
		return nil, fmt.Errorf("invalid socks port %d", opts.SocksPort)
	}
	bindHost := strings.TrimSpace(opts.BindHost)
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	port := opts.Port
	if port <= 0 || port > 65535 {
		if opts.SocksPort < 65535 {
			port = opts.SocksPort + 1
		} else {
			port = 10809
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	b := &httpSocksBridge{
		ln:          ln,
		socksAddr:   net.JoinHostPort("127.0.0.1", strconv.Itoa(opts.SocksPort)),
		port:        port,
		bindHost:    bindHost,
		socksPort:   opts.SocksPort,
		authEnabled: opts.AuthEnabled,
		authUser:    opts.AuthUser,
		authPass:    opts.AuthPass,
	}
	b.wg.Add(1)
	go b.acceptLoop()
	authLabel := "none"
	if b.authEnabled {
		authLabel = "userpass"
	}
	fmt.Fprintf(os.Stderr, "http bridge listening on %s -> socks5://%s (auth=%s)\n", ln.Addr(), b.socksAddr, authLabel)
	return b, nil
}

func (b *httpSocksBridge) addr() string {
	if b == nil || b.ln == nil {
		return ""
	}
	return b.ln.Addr().String()
}

func (b *httpSocksBridge) close() {
	b.closeOnce.Do(func() {
		_ = b.ln.Close()
	})
	done := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (b *httpSocksBridge) acceptLoop() {
	defer b.wg.Done()
	for {
		conn, err := b.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		b.wg.Add(1)
		go func() {
			defer b.wg.Done()
			b.handle(conn)
		}()
	}
}

func (b *httpSocksBridge) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})

	if !b.authorized(conn, req) {
		writeHTTPProxyAuthRequired(conn)
		return
	}

	if req.Method == http.MethodConnect {
		host, port, err := splitHostPortDefault(req.Host, 443)
		if err != nil {
			writeHTTPError(conn, http.StatusBadRequest, err.Error())
			return
		}
		upstream, err := socks5Dial(b.socksAddr, host, port, b.socksUser(), b.socksPass())
		if err != nil {
			writeHTTPError(conn, http.StatusBadGateway, err.Error())
			return
		}
		defer upstream.Close()
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\nProxy-Agent: multdnstt\r\n\r\n"); err != nil {
			return
		}
		pipeBoth(conn, br, upstream)
		return
	}

	// Plain HTTP proxy request: the request line carries an absolute URI.
	target := req.URL
	if target == nil || !target.IsAbs() {
		writeHTTPError(conn, http.StatusBadRequest, "expected an absolute proxy request URI")
		return
	}
	host, port, err := splitHostPortDefault(target.Host, 80)
	if err != nil {
		writeHTTPError(conn, http.StatusBadRequest, err.Error())
		return
	}
	upstream, err := socks5Dial(b.socksAddr, host, port, b.socksUser(), b.socksPass())
	if err != nil {
		writeHTTPError(conn, http.StatusBadGateway, err.Error())
		return
	}
	defer upstream.Close()

	// Convert the absolute-form proxy request into an origin-form request.
	outURL := &url.URL{Path: target.Path, RawPath: target.RawPath, RawQuery: target.RawQuery}
	req.URL = outURL
	req.RequestURI = ""
	req.Host = target.Host
	req.Header.Del("Proxy-Connection")
	req.Header.Del("Proxy-Authenticate")
	req.Header.Del("Proxy-Authorization")
	req.Close = true
	req.Header.Set("Connection", "close")
	if err := req.Write(upstream); err != nil {
		return
	}
	_, _ = io.Copy(conn, upstream)
}

func (b *httpSocksBridge) socksUser() string {
	if b.authEnabled {
		return b.authUser
	}
	return ""
}

func (b *httpSocksBridge) socksPass() string {
	if b.authEnabled {
		return b.authPass
	}
	return ""
}

func (b *httpSocksBridge) authorized(conn net.Conn, req *http.Request) bool {
	if !b.authEnabled {
		return true
	}
	header := strings.TrimSpace(req.Header.Get("Proxy-Authorization"))
	if header == "" && isLoopbackConn(conn) {
		// Windows' system proxy (WinINET) cannot send Proxy-Authorization, so
		// loopback requests without credentials stay usable. LAN clients and
		// any explicit bad credentials still have to authenticate.
		return true
	}
	const prefix = "Basic "
	if len(header) < len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(prefix):]))
	if err != nil {
		return false
	}
	user, pass, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return false
	}
	return bridgeSecureEqual(user, b.authUser) && bridgeSecureEqual(pass, b.authPass)
}

func isLoopbackConn(conn net.Conn) bool {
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

func bridgeSecureEqual(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

func writeHTTPError(w io.Writer, status int, message string) {
	body := message + "\n"
	_, _ = fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(body), body)
}

func writeHTTPProxyAuthRequired(w io.Writer) {
	body := "proxy authentication required\n"
	_, _ = fmt.Fprintf(w, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"multdnstt\"\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
}

func splitHostPortDefault(hostport string, defaultPort int) (string, int, error) {
	hostport = strings.TrimSpace(hostport)
	if hostport == "" {
		return "", 0, errors.New("empty host")
	}
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		port, err := strconv.Atoi(p)
		if err != nil || port <= 0 || port > 65535 {
			return "", 0, fmt.Errorf("invalid port %q", p)
		}
		return h, port, nil
	}
	// No port present.
	if strings.HasPrefix(hostport, "[") && strings.HasSuffix(hostport, "]") {
		hostport = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
	}
	return hostport, defaultPort, nil
}

// socks5Dial opens a SOCKS5 CONNECT tunnel to host:port through the local
// balancer. Host names are sent as-is (ATYP domain) so the remote SSH server
// resolves them. Optional RFC 1929 username/password credentials are sent when
// the balancer requires them.
func socks5Dial(socksAddr, host string, port int, user, pass string) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", socksAddr, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("socks dial: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = conn.Close()
		}
	}()

	// The tunnel can take a while to establish the SSH channel.
	_ = conn.SetDeadline(time.Now().Add(40 * time.Second))
	if _, err := conn.Write([]byte{0x05, 0x02, 0x00, 0x02}); err != nil {
		return nil, err
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, err
	}
	if resp[0] != 0x05 {
		return nil, errors.New("invalid socks5 greeting reply")
	}
	switch resp[1] {
	case 0x00:
		// no auth
	case 0x02:
		if len(user) > 255 || len(pass) > 255 {
			return nil, errors.New("socks5 credentials too long")
		}
		auth := make([]byte, 0, 3+len(user)+len(pass))
		auth = append(auth, 0x01, byte(len(user)))
		auth = append(auth, user...)
		auth = append(auth, byte(len(pass)))
		auth = append(auth, pass...)
		if _, err := conn.Write(auth); err != nil {
			return nil, err
		}
		aresp := make([]byte, 2)
		if _, err := io.ReadFull(conn, aresp); err != nil {
			return nil, err
		}
		if aresp[0] != 0x01 || aresp[1] != 0x00 {
			return nil, errors.New("socks5 username/password authentication failed")
		}
	default:
		return nil, errors.New("socks5 server rejected available auth methods")
	}

	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00)
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return nil, errors.New("host name too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return nil, err
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return nil, err
	}
	if head[0] != 0x05 {
		return nil, errors.New("invalid socks5 reply")
	}
	if head[1] != 0x00 {
		return nil, fmt.Errorf("socks5 connect failed (code %d)", head[1])
	}
	var skip int
	switch head[3] {
	case 0x01:
		skip = 4 + 2
	case 0x04:
		skip = 16 + 2
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(conn, l); err != nil {
			return nil, err
		}
		skip = int(l[0]) + 2
	default:
		return nil, errors.New("invalid socks5 reply address type")
	}
	if _, err := io.ReadFull(conn, make([]byte, skip)); err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	ok = true
	return conn, nil
}

func pipeBoth(raw net.Conn, clientReader *bufio.Reader, upstream net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, clientReader)
		if cw, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(raw, upstream)
		if cw, ok := raw.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	_ = raw.Close()
	_ = upstream.Close()
}
