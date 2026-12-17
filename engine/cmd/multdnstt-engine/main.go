// Command multdnstt-engine is the Windows (and cross-platform) sidecar for the
// multdnstt WPF client. It wraps the original gomobile-oriented package core
// with a tiny newline-delimited JSON RPC over stdin/stdout so the UI process
// can own the engine without any C/JNI bridge.
//
// Protocol
//
//	request : {"id":<int>,"method":"<name>","params":{...}}\n
//	response: {"id":<int>,"ok":true,"result":<any>}\n
//	       or {"id":<int>,"ok":false,"error":"<message>"}\n
//
// stdout carries protocol frames only; diagnostics go to stderr.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emmaneyboy/multdnstt/core"
)

type request struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type response struct {
	ID     int64  `json:"id"`
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

type server struct {
	// opMu serialises create/start/stop/close/updateConfig/tun calls.
	opMu sync.Mutex
	// writeMu serialises stdout frames.
	writeMu sync.Mutex
	out     *bufio.Writer

	engine     *core.Engine
	engineRaw  string // last config JSON passed to create/updateConfig
	lc         listenerConfig
	httpBridge *httpSocksBridge
	tun        *tunManager
}

func newServer(out io.Writer) *server {
	return &server{
		out: bufio.NewWriter(out),
		tun: newTunManager(),
		lc: listenerConfig{
			SocksPort:   10808,
			UdpgwPort:   7300,
			Bind:        "127.0.0.1",
			HttpPort:    10809,
			AuthMode:    "none",
		},
	}
}

func (s *server) reply(r response) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	data, err := json.Marshal(r)
	if err != nil {
		data = []byte(`{"id":0,"ok":false,"error":"marshal response failed"}`)
	}
	_, _ = s.out.Write(data)
	_ = s.out.WriteByte('\n')
	_ = s.out.Flush()
}

type listenerConfig struct {
	SocksPort    int // effective engine SOCKS listen port
	UdpgwPort    int
	ShareEnabled bool
	Bind         string // effective listener bind host
	ShareSocks   int
	ShareHttp    int
	HttpPort     int // effective HTTP bridge listen port
	AuthEnabled  bool
	AuthMode     string
	AuthUser     string
	AuthPass     string
}

// parseListenerConfig extracts the SOCKS/UDPGW ports and the effective share
// (Hotshare) bind/auth configuration from a raw engine config. It mirrors the
// defaults in core.Config so the sidecar listens on exactly the same address
// the engine reports.
func parseListenerConfig(raw string) listenerConfig {
	lc := listenerConfig{
		SocksPort: 10808,
		UdpgwPort: 7300,
		Bind:      "127.0.0.1",
		ShareSocks: 10808,
		ShareHttp: 10809,
		HttpPort:  10809,
		AuthMode:  "none",
	}
	var probe struct {
		SocksPort int `json:"socksPort"`
		UdpGwPort int `json:"udpgwPort"`
		Share     struct {
			Enabled   bool   `json:"enabled"`
			Bind      string `json:"bind"`
			SocksPort int    `json:"socksPort"`
			HttpPort  int    `json:"httpPort"`
			Auth      struct {
				Mode     string `json:"mode"`
				Username string `json:"username"`
				Password string `json:"password"`
			} `json:"auth"`
		} `json:"share"`
	}
	_ = json.Unmarshal([]byte(raw), &probe)
	if probe.SocksPort >= 1024 && probe.SocksPort <= 65535 {
		lc.SocksPort = probe.SocksPort
	}
	if probe.UdpGwPort >= 1024 && probe.UdpGwPort <= 65535 {
		lc.UdpgwPort = probe.UdpGwPort
	}
	shareSocks := lc.SocksPort
	if probe.Share.SocksPort >= 1024 && probe.Share.SocksPort <= 65535 {
		shareSocks = probe.Share.SocksPort
	}
	shareHttp := 10809
	if shareSocks < 65535 {
		shareHttp = shareSocks + 1
	}
	if probe.Share.HttpPort >= 1024 && probe.Share.HttpPort <= 65535 {
		shareHttp = probe.Share.HttpPort
	}
	lc.ShareSocks = shareSocks
	lc.ShareHttp = shareHttp
	lc.ShareEnabled = probe.Share.Enabled
	if lc.ShareEnabled {
		bind := strings.TrimSpace(probe.Share.Bind)
		if bind == "" {
			bind = "0.0.0.0"
		}
		lc.Bind = bind
		lc.SocksPort = shareSocks
		lc.HttpPort = shareHttp
		mode := strings.ToLower(strings.TrimSpace(probe.Share.Auth.Mode))
		if mode != "" && mode != "none" && mode != "off" && mode != "disabled" &&
			(strings.TrimSpace(probe.Share.Auth.Username) != "" || probe.Share.Auth.Password != "") {
			lc.AuthEnabled = true
			lc.AuthMode = "userpass"
			lc.AuthUser = strings.TrimSpace(probe.Share.Auth.Username)
			lc.AuthPass = probe.Share.Auth.Password
		}
	} else {
		lc.Bind = "127.0.0.1"
		if lc.SocksPort < 65535 {
			lc.HttpPort = lc.SocksPort + 1
		} else {
			lc.HttpPort = 10809
		}
	}
	return lc
}

func (lc listenerConfig) bridgeOptions() httpBridgeOptions {
	return httpBridgeOptions{
		BindHost:    lc.Bind,
		Port:        lc.HttpPort,
		SocksPort:   lc.SocksPort,
		AuthEnabled: lc.AuthEnabled,
		AuthUser:    lc.AuthUser,
		AuthPass:    lc.AuthPass,
	}
}

func bridgeConfigChanged(a, b listenerConfig) bool {
	return a.ShareEnabled != b.ShareEnabled ||
		a.Bind != b.Bind ||
		a.SocksPort != b.SocksPort ||
		a.HttpPort != b.HttpPort ||
		a.AuthEnabled != b.AuthEnabled ||
		a.AuthUser != b.AuthUser ||
		a.AuthPass != b.AuthPass
}

func (s *server) handle(req request) (any, error) {
	rawParams := strings.TrimSpace(string(req.Params))
	if rawParams == "" || rawParams == "null" {
		rawParams = "{}"
	}

	switch req.Method {
	case "version":
		return map[string]any{"version": core.Version()}, nil

	case "create":
		var p struct {
			ConfigJSON string `json:"configJson"`
		}
		if err := json.Unmarshal([]byte(rawParams), &p); err != nil {
			return nil, err
		}
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.engine != nil {
			_ = s.engine.Stop()
			_ = s.engine.Close()
			s.stopHTTPBridgeLocked()
			s.engine = nil
		}
		eng, err := core.NewEngine(p.ConfigJSON)
		if err != nil {
			return nil, err
		}
		s.engine = eng
		s.engineRaw = p.ConfigJSON
		s.lc = parseListenerConfig(p.ConfigJSON)
		return map[string]any{"version": core.Version()}, nil

	case "start":
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.engine == nil {
			return nil, errors.New("engine not created")
		}
		// Re-read listener configuration from the latest stored config.
		s.lc = parseListenerConfig(s.engineRaw)
		if err := s.engine.Start(); err != nil {
			return nil, err
		}
		if s.httpBridge != nil {
			s.httpBridge.close()
			s.httpBridge = nil
		}
		bridge, err := startHTTPBridgeWithOptions(s.lc.bridgeOptions())
		if err != nil {
			fmt.Fprintf(os.Stderr, "http bridge unavailable on %s:%d: %v\n", s.lc.Bind, s.lc.HttpPort, err)
		} else {
			s.httpBridge = bridge
		}
		return map[string]any{
			"running":          true,
			"httpProxyPort":    s.httpPort(),
			"httpProxyRunning": s.httpBridge != nil,
			"shareEnabled":     s.lc.ShareEnabled,
			"shareBind":        s.lc.Bind,
		}, nil

	case "stop":
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.engine == nil {
			return map[string]any{"running": false}, nil
		}
		_ = s.engine.Stop()
		s.stopHTTPBridgeLocked()
		return map[string]any{"running": false}, nil

	case "close":
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.engine != nil {
			_ = s.engine.Stop()
			_ = s.engine.Close()
			s.engine = nil
		}
		s.stopHTTPBridgeLocked()
		_ = s.tun.stop()
		return map[string]any{"closed": true}, nil

	case "isRunning":
		if s.engine == nil {
			return map[string]any{"running": false}, nil
		}
		return map[string]any{"running": s.engine.IsRunning()}, nil

	case "updateConfig":
		var p struct {
			ConfigJSON string `json:"configJson"`
		}
		if err := json.Unmarshal([]byte(rawParams), &p); err != nil {
			return nil, err
		}
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.engine == nil {
			return nil, errors.New("engine not created")
		}
		oldLC := s.lc
		if s.engineRaw != "" {
			oldLC = parseListenerConfig(s.engineRaw)
		}
		raw, err := s.engine.UpdateConfig(p.ConfigJSON)
		if err != nil {
			return nil, err
		}
		s.engineRaw = p.ConfigJSON
		newLC := parseListenerConfig(p.ConfigJSON)
		s.lc = newLC
		httpRebound := false
		if s.engine.IsRunning() && bridgeConfigChanged(oldLC, newLC) {
			s.stopHTTPBridgeLocked()
			bridge, berr := startHTTPBridgeWithOptions(newLC.bridgeOptions())
			if berr != nil {
				fmt.Fprintf(os.Stderr, "http bridge rebind failed on %s:%d: %v\n", newLC.Bind, newLC.HttpPort, berr)
			} else {
				s.httpBridge = bridge
				httpRebound = true
				authLabel := "none"
				if newLC.AuthEnabled {
					authLabel = "userpass"
				}
				fmt.Fprintf(os.Stderr, "listener bind change: http bridge %s:%d -> socks5://127.0.0.1:%d (share=%t, auth=%s)\n",
					newLC.Bind, newLC.HttpPort, newLC.SocksPort, newLC.ShareEnabled, authLabel)
			}
		}
		var report any
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			return raw, nil
		}
		if m, ok := report.(map[string]any); ok {
			m["httpProxyRebounded"] = httpRebound
			return m, nil
		}
		return report, nil

	case "snapshot":
		if s.engine == nil {
			return json.RawMessage(`{"running":false,"clones":[],"resolvers":[],"share":{"enabled":false,"active":false}}`), nil
		}
		raw := s.engine.Snapshot()
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return json.RawMessage(raw), nil
		}
		lc := parseListenerConfig(s.engineRaw)
		running := s.engine.IsRunning()
		socksAddr, _ := doc["socksAddr"].(string)
		if socksAddr == "" {
			socksAddr = net.JoinHostPort(lc.Bind, strconv.Itoa(lc.SocksPort))
		}
		httpAddr := ""
		httpRunning := s.httpBridge != nil
		if s.httpBridge != nil {
			httpAddr = s.httpBridge.addr()
		}
		if httpAddr == "" {
			httpAddr = net.JoinHostPort(lc.Bind, strconv.Itoa(lc.HttpPort))
		}
		doc["share"] = map[string]any{
			"enabled":     lc.ShareEnabled,
			"active":      lc.ShareEnabled && running,
			"bind":        lc.Bind,
			"socksAddr":   socksAddr,
			"socksPort":   lc.SocksPort,
			"httpAddr":    httpAddr,
			"httpPort":    lc.HttpPort,
			"httpRunning": httpRunning,
			"authMode":    lc.AuthMode,
			"hasAuth":     lc.AuthEnabled,
		}
		return doc, nil

	case "resetStats":
		if s.engine != nil {
			s.engine.ResetStats()
		}
		return map[string]any{"ok": true}, nil

	case "drainLogs":
		if s.engine == nil {
			return json.RawMessage(`[]`), nil
		}
		return json.RawMessage(s.engine.DrainLogs()), nil

	case "ping":
		var p struct {
			Request json.RawMessage `json:"request"`
		}
		if err := json.Unmarshal([]byte(rawParams), &p); err != nil {
			return nil, err
		}
		if s.engine == nil {
			return nil, errors.New("engine not created")
		}
		if len(p.Request) == 0 {
			p.Request = json.RawMessage(`{}`)
		}
		return json.RawMessage(s.engine.Ping(string(p.Request))), nil

	case "recoverClone":
		var p struct {
			CloneID string `json:"cloneId"`
		}
		if err := json.Unmarshal([]byte(rawParams), &p); err != nil {
			return nil, err
		}
		if s.engine == nil {
			return nil, errors.New("engine not created")
		}
		if strings.TrimSpace(p.CloneID) == "" {
			return nil, errors.New("cloneId is required")
		}
		if !s.engine.RecoverClone(p.CloneID) {
			return nil, fmt.Errorf("clone %q not found", p.CloneID)
		}
		return map[string]any{"ok": true, "cloneId": p.CloneID}, nil

	case "notifyNetworkChange":
		if s.engine != nil {
			s.engine.NotifyNetworkChange()
		}
		return map[string]any{"ok": true}, nil

	case "setBindInterface":
		var p struct {
			IfIndex int `json:"ifIndex"`
		}
		if err := json.Unmarshal([]byte(rawParams), &p); err != nil {
			return nil, err
		}
		if s.engine != nil {
			s.engine.SetBindInterface(p.IfIndex)
		}
		return map[string]any{"ifIndex": p.IfIndex}, nil

	case "httpProxy":
		lc := s.lc
		if s.engineRaw != "" {
			lc = parseListenerConfig(s.engineRaw)
		}
		return map[string]any{
			"port":    lc.HttpPort,
			"running": s.httpBridge != nil,
			"bind":    lc.Bind,
			"auth":    lc.AuthEnabled,
		}, nil

	case "tunStart":
		var p tunRequest
		if err := json.Unmarshal([]byte(rawParams), &p); err != nil {
			return nil, err
		}
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if strings.TrimSpace(p.RemoteHost) != "" {
			// Link mode: the proxy is remote, so the local engine is unused.
			if p.RemotePort <= 0 || p.RemotePort > 65535 {
				return nil, errors.New("remote proxy port must be 1-65535")
			}
			p.SocksUser = p.RemoteUser
			p.SocksPass = p.RemotePass
		} else {
			s.lc = parseListenerConfig(s.engineRaw)
			if p.SocksPort == 0 {
				p.SocksPort = s.lc.SocksPort
			}
			if s.lc.AuthEnabled {
				p.SocksUser = s.lc.AuthUser
				p.SocksPass = s.lc.AuthPass
			}
		}
		if err := s.tun.start(p); err != nil {
			return nil, err
		}
		return s.tun.status(), nil

	case "tunStop":
		s.opMu.Lock()
		defer s.opMu.Unlock()
		_ = s.tun.stop()
		return s.tun.status(), nil

	case "tunStatus":
		return s.tun.status(), nil

	case "shutdown":
		go func() {
			// Let the reply frame flush before the process exits.
			time.Sleep(150 * time.Millisecond)
			s.opMu.Lock()
			defer s.opMu.Unlock()
			if s.engine != nil {
				_ = s.engine.Stop()
				_ = s.engine.Close()
				s.engine = nil
			}
			s.stopHTTPBridgeLocked()
			_ = s.tun.stop()
			os.Exit(0)
		}()
		return map[string]any{"bye": true}, nil

	default:
		return nil, fmt.Errorf("unknown method %q", req.Method)
	}
}

func (s *server) stopHTTPBridgeLocked() {
	if s.httpBridge != nil {
		s.httpBridge.close()
		s.httpBridge = nil
	}
}

func (s *server) httpPort() int {
	if s.lc.HttpPort >= 1 && s.lc.HttpPort <= 65535 {
		return s.lc.HttpPort
	}
	if s.lc.SocksPort <= 0 || s.lc.SocksPort >= 65535 {
		return 10809
	}
	return s.lc.SocksPort + 1
}

func main() {
	srv := newServer(os.Stdout)
	// Line-buffered diagnostic output for the host process.
	fmt.Fprintf(os.Stderr, "multdnstt-engine %s ready\n", core.Version())

	reader := bufio.NewReaderSize(os.Stdin, 1<<20)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				var req request
				if jerr := json.Unmarshal([]byte(trimmed), &req); jerr != nil {
					srv.reply(response{ID: 0, OK: false, Error: "invalid request json: " + jerr.Error()})
				} else {
					go func(req request) {
						res, herr := srv.handle(req)
						if herr != nil {
							srv.reply(response{ID: req.ID, OK: false, Error: herr.Error()})
							return
						}
						srv.reply(response{ID: req.ID, OK: true, Result: res})
					}(req)
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				fmt.Fprintf(os.Stderr, "stdin read error: %v\n", err)
			}
			break
		}
	}

	// Parent went away (stdin closed): clean up and exit.
	srv.opMu.Lock()
	if srv.engine != nil {
		_ = srv.engine.Stop()
		_ = srv.engine.Close()
	}
	srv.stopHTTPBridgeLocked()
	_ = srv.tun.stop()
	srv.opMu.Unlock()
}
