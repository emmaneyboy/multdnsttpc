package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func freePortPair(t *testing.T) (int, int) {
	t.Helper()
	for i := 0; i < 50; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		p := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		if p <= 0 || p >= 65534 {
			continue
		}
		probe, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p+1))
		if err != nil {
			continue
		}
		_ = probe.Close()
		return p, p + 1
	}
	t.Fatal("could not find a free port pair")
	return 0, 0
}

func rpcCall(t *testing.T, s *server, method string, params any) (map[string]any, error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	res, herr := s.handle(request{Method: method, Params: raw})
	if herr != nil {
		return nil, herr
	}
	if m, ok := res.(map[string]any); ok {
		return m, nil
	}
	b, _ := json.Marshal(res)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func shareMap(t *testing.T, snap map[string]any) map[string]any {
	t.Helper()
	m, ok := snap["share"].(map[string]any)
	if !ok {
		t.Fatalf("snapshot share is not an object: %#v", snap["share"])
	}
	return m
}

func TestHotshareRebindSnapshotAndAuth(t *testing.T) {
	socksPort, httpPort := freePortPair(t)
	baseConfig := func(share map[string]any) string {
		cfg := map[string]any{
			"socksPort":     socksPort,
			"udpgwEnabled":  false,
			"autoReconnect": false,
			"logLevel":      "info",
			"clones": []map[string]any{{
				"id": "test-1", "name": "test", "profileId": "p1", "enabled": false,
				"domain": "t.example.com", "publicKey": strings.Repeat("0", 64),
				"sshHost": "127.0.0.1", "sshPort": 22, "sshUser": "root",
				"resolvers": []map[string]any{{"id": "r1", "name": "CF", "address": "1.1.1.1:53", "type": "udp"}},
			}},
		}
		if share != nil {
			cfg["share"] = share
		}
		b, _ := json.Marshal(cfg)
		return string(b)
	}

	s := newServer(io.Discard)
	defer func() { _, _ = rpcCall(t, s, "close", map[string]any{}) }()

	if _, err := rpcCall(t, s, "create", map[string]any{"configJson": baseConfig(nil)}); err != nil {
		t.Fatalf("create: %v", err)
	}
	startRes, err := rpcCall(t, s, "start", map[string]any{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if startRes["httpProxyRunning"] != true {
		t.Fatalf("http bridge not running: %#v", startRes)
	}

	snap, err := rpcCall(t, s, "snapshot", map[string]any{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	share := shareMap(t, snap)
	if share["enabled"] != false || share["active"] != false {
		t.Fatalf("share should start off: %#v", share)
	}
	if snap["socksAddr"] != fmt.Sprintf("127.0.0.1:%d", socksPort) {
		t.Fatalf("loopback socks addr = %#v", snap["socksAddr"])
	}

	// Enable Hotshare with auth on loopback (keeps the test firewall-safe).
	shareCfg := map[string]any{
		"enabled": true, "bind": "127.0.0.1", "socksPort": socksPort, "httpPort": httpPort,
		"auth": map[string]any{"mode": "userpass", "username": "user", "password": "p@ss"},
	}
	report, err := rpcCall(t, s, "updateConfig", map[string]any{"configJson": baseConfig(shareCfg)})
	if err != nil {
		t.Fatalf("updateConfig share on: %v", err)
	}
	if report["socksRebound"] != true || report["httpProxyRebounded"] != true {
		t.Fatalf("expected listener rebind report: %#v", report)
	}
	snap, err = rpcCall(t, s, "snapshot", map[string]any{})
	if err != nil {
		t.Fatalf("snapshot after share on: %v", err)
	}
	share = shareMap(t, snap)
	if share["enabled"] != true || share["active"] != true || share["authMode"] != "userpass" || share["hasAuth"] != true {
		t.Fatalf("unexpected share snapshot: %#v", share)
	}
	if share["httpRunning"] != true || fmt.Sprint(share["httpPort"]) != fmt.Sprint(httpPort) {
		t.Fatalf("unexpected share http info: %#v", share)
	}

	// SOCKS5 RFC 1929: bad credentials rejected, good credentials accepted.
	socksAuth := func(user, pass string) byte {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", socksPort), 3*time.Second)
		if err != nil {
			t.Fatalf("dial socks: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := conn.Write([]byte{0x05, 0x01, 0x02}); err != nil {
			t.Fatalf("write socks greeting: %v", err)
		}
		greet := make([]byte, 2)
		if _, err := io.ReadFull(conn, greet); err != nil {
			t.Fatalf("read socks greeting: %v", err)
		}
		if greet[0] != 0x05 || greet[1] != 0x02 {
			t.Fatalf("unexpected socks greeting: %v", greet)
		}
		auth := []byte{0x01, byte(len(user))}
		auth = append(auth, user...)
		auth = append(auth, byte(len(pass)))
		auth = append(auth, pass...)
		if _, err := conn.Write(auth); err != nil {
			t.Fatalf("write socks auth: %v", err)
		}
		resp := make([]byte, 2)
		if _, err := io.ReadFull(conn, resp); err != nil {
			t.Fatalf("read socks auth reply: %v", err)
		}
		if resp[0] != 0x01 {
			t.Fatalf("unexpected socks auth reply: %v", resp)
		}
		return resp[1]
	}
	if status := socksAuth("user", "wrong"); status == 0 {
		t.Fatal("bad SOCKS credentials were accepted")
	}
	if status := socksAuth("user", "p@ss"); status != 0 {
		t.Fatalf("good SOCKS credentials rejected: status %d", status)
	}

	// HTTP bridge rejects explicit bad credentials from loopback with 407.
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", httpPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial http bridge: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	bad := base64.StdEncoding.EncodeToString([]byte("user:wrong"))
	_, _ = io.WriteString(conn, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\nProxy-Authorization: Basic "+bad+"\r\n\r\n")
	line, err := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if err != nil || !strings.Contains(line, " 407 ") {
		t.Fatalf("HTTP bridge bad auth status = %q, err=%v", line, err)
	}

	// Disabling share rebinds listeners to loopback and marks share inactive.
	report, err = rpcCall(t, s, "updateConfig", map[string]any{"configJson": baseConfig(nil)})
	if err != nil {
		t.Fatalf("updateConfig share off: %v", err)
	}
	if report["httpProxyRebounded"] != true {
		t.Fatalf("expected http bridge rebind on disable: %#v", report)
	}
	snap, err = rpcCall(t, s, "snapshot", map[string]any{})
	if err != nil {
		t.Fatalf("snapshot after share off: %v", err)
	}
	share = shareMap(t, snap)
	if share["enabled"] != false || share["active"] != false || share["authMode"] != "none" || share["hasAuth"] != false {
		t.Fatalf("unexpected share snapshot after disable: %#v", share)
	}
	if snap["socksAddr"] != fmt.Sprintf("127.0.0.1:%d", socksPort) {
		t.Fatalf("socks did not return to loopback: %#v", snap["socksAddr"])
	}
}
