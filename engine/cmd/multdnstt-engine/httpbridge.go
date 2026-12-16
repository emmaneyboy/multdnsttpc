package main

import (
	"bufio"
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

// httpSocksBridge is a loopback-only HTTP proxy (plain HTTP + CONNECT) that
// forwards every request to the engine's SOCKS5 balancer. The Windows system
// proxy setting only understands HTTP proxies, so this bridge is what makes
// "system proxy mode" usable from browsers without extra configuration.
type httpSocksBridge struct {
	ln        net.Listener
	socksAddr string
	port      int
	wg        sync.WaitGroup
	closeOnce sync.Once
}

func startHTTPBridge(socksPort int) (*httpSocksBridge, error) {
	if socksPort <= 0 || socksPort >= 65535 {
		return nil, fmt.Errorf("invalid socks port %d", socksPort)
	}
	port := socksPort + 1
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	b := &httpSocksBridge{
		ln:        ln,
		socksAddr: net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort)),
		port:      port,
	}
	b.wg.Add(1)
	go b.acceptLoop()
	fmt.Fprintf(os.Stderr, "http bridge listening on 127.0.0.1:%d -> socks5://%s\n", port, b.socksAddr)
	return b, nil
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

	if req.Method == http.MethodConnect {
		host, port, err := splitHostPortDefault(req.Host, 443)
		if err != nil {
			writeHTTPError(conn, http.StatusBadRequest, err.Error())
			return
		}
		upstream, err := socks5Dial(b.socksAddr, host, port)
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
	upstream, err := socks5Dial(b.socksAddr, host, port)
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

func writeHTTPError(w io.Writer, status int, message string) {
	body := message + "\n"
	_, _ = fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(body), body)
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
// resolves them.
func socks5Dial(socksAddr, host string, port int) (net.Conn, error) {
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
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return nil, err
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, err
	}
	if resp[0] != 0x05 || resp[1] != 0x00 {
		return nil, errors.New("socks5 server rejected no-auth")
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
