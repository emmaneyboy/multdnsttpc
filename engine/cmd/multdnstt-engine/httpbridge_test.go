package main

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// mockSocks starts a tiny SOCKS5 server (no-auth, CONNECT only) that emulates
// an origin server after the handshake: an HTTP request receives a fixed HTTP
// response, anything else is echoed back.
func mockSocks(t *testing.T, requests chan<- string) (port int, closeFn func()) {
	t.Helper()
	for attempt := 0; attempt < 20; attempt++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		p := ln.Addr().(*net.TCPAddr).Port
		// The bridge listens on socksPort+1; make sure that port is free too.
		probe, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p+1))
		if err != nil {
			_ = ln.Close()
			continue
		}
		_ = probe.Close()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go handleMockSocks(c, requests)
			}
		}()
		return p, func() { _ = ln.Close() }
	}
	t.Fatalf("could not find a free port pair")
	return 0, nil
}

func handleMockSocks(c net.Conn, requests chan<- string) {
	defer c.Close()
	br := bufio.NewReader(c)
	head := make([]byte, 2)
	if _, err := io.ReadFull(br, head); err != nil {
		return
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(br, req); err != nil {
		return
	}
	switch req[3] {
	case 0x01:
		if _, err := io.ReadFull(br, make([]byte, 4+2)); err != nil {
			return
		}
	case 0x04:
		if _, err := io.ReadFull(br, make([]byte, 16+2)); err != nil {
			return
		}
	case 0x03:
		l, err := br.ReadByte()
		if err != nil {
			return
		}
		if _, err := io.ReadFull(br, make([]byte, int(l)+2)); err != nil {
			return
		}
	default:
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}

	// Emulate an origin server.
	first, err := br.ReadByte()
	if err != nil {
		return
	}
	if first == 'G' || first == 'P' || first == 'H' {
		var sb strings.Builder
		sb.WriteByte(first)
		for {
			b, err := br.ReadByte()
			if err != nil {
				return
			}
			sb.WriteByte(b)
			if strings.HasSuffix(sb.String(), "\r\n\r\n") {
				break
			}
		}
		if requests != nil {
			requests <- sb.String()
		}
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 15\r\nConnection: close\r\n\r\nhello-from-mock")
		return
	}
	_, _ = c.Write([]byte{first})
	_, _ = io.Copy(c, br)
}

func TestHTTPBridgePlainHTTPAndConnect(t *testing.T) {
	requests := make(chan string, 4)
	socksPort, closeMock := mockSocks(t, requests)
	defer closeMock()

	bridge, err := startHTTPBridge(socksPort)
	if err != nil {
		t.Fatalf("startHTTPBridge: %v", err)
	}
	defer bridge.close()

	// --- Plain HTTP through the proxy ---
	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", bridge.port))
	client := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			Proxy:             http.ProxyURL(proxyURL),
			DisableKeepAlives: true,
		},
	}
	resp, err := client.Get("http://example.test:8080/hello?x=1")
	if err != nil {
		t.Fatalf("GET via bridge: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "hello-from-mock" {
		t.Fatalf("unexpected response: %d %q", resp.StatusCode, body)
	}
	select {
	case req := <-requests:
		if !strings.HasPrefix(req, "GET /hello?x=1 HTTP/1.1\r\n") {
			t.Fatalf("request was not rewritten to origin form: %q", req)
		}
		if !strings.Contains(req, "Host: example.test:8080") {
			t.Fatalf("host header missing: %q", req)
		}
		if strings.Contains(strings.ToLower(req), "proxy-connection") {
			t.Fatalf("proxy-connection header leaked: %q", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("mock origin did not receive the request")
	}

	// --- CONNECT tunnel through the proxy ---
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", bridge.port), 5*time.Second)
	if err != nil {
		t.Fatalf("dial bridge: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\n\r\n"); err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if !strings.HasPrefix(status, "HTTP/1.1 200") {
		t.Fatalf("CONNECT failed: %q", status)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read CONNECT headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write tunnel data: %v", err)
	}
	echo := make([]byte, 4)
	if _, err := io.ReadFull(br, echo); err != nil {
		t.Fatalf("read echoed tunnel data: %v", err)
	}
	if string(echo) != "ping" {
		t.Fatalf("unexpected tunnel echo %q", echo)
	}
}

func TestHTTPBridgeBasicAuth(t *testing.T) {
	socksPort, closeMock := mockSocks(t, nil)
	defer closeMock()

	bridge, err := startHTTPBridgeWithOptions(httpBridgeOptions{
		BindHost:    "127.0.0.1",
		Port:        socksPort + 1,
		SocksPort:   socksPort,
		AuthEnabled: true,
		AuthUser:    "user",
		AuthPass:    "p@ss",
	})
	if err != nil {
		t.Fatalf("startHTTPBridgeWithOptions: %v", err)
	}
	defer bridge.close()

	connectStatus := func(auth string) string {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", bridge.port), 5*time.Second)
		if err != nil {
			t.Fatalf("dial bridge: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		req := "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\n"
		if auth != "" {
			req += "Proxy-Authorization: " + auth + "\r\n"
		}
		req += "\r\n"
		if _, err := io.WriteString(conn, req); err != nil {
			t.Fatalf("write CONNECT: %v", err)
		}
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil {
			t.Fatalf("read CONNECT status: %v", err)
		}
		return strings.TrimSpace(line)
	}

	bad := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:wrong"))
	if status := connectStatus(bad); !strings.Contains(status, " 407 ") {
		t.Fatalf("bad credentials status = %q, want 407", status)
	}
	good := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:p@ss"))
	if status := connectStatus(good); !strings.Contains(status, " 200 ") {
		t.Fatalf("good credentials status = %q, want 200", status)
	}
	// Loopback without credentials stays usable for the Windows system proxy.
	if status := connectStatus(""); !strings.Contains(status, " 200 ") {
		t.Fatalf("loopback no-auth status = %q, want 200", status)
	}
}

func TestSplitHostPortDefault(t *testing.T) {
	cases := []struct {
		in   string
		host string
		port int
	}{
		{"example.test:443", "example.test", 443},
		{"example.test", "example.test", 80},
		{"1.1.1.1:853", "1.1.1.1", 853},
		{"[2001:db8::1]:443", "2001:db8::1", 443},
		{"[2001:db8::1]", "2001:db8::1", 80},
	}
	for _, tc := range cases {
		h, p, err := splitHostPortDefault(tc.in, 80)
		if err != nil || h != tc.host || p != tc.port {
			t.Errorf("splitHostPortDefault(%q) = %q,%d,%v; want %q,%d", tc.in, h, p, err, tc.host, tc.port)
		}
	}
	if _, _, err := splitHostPortDefault("", 80); err == nil {
		t.Errorf("empty host should fail")
	}
}
