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
	"os"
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

	engine      *core.Engine
	engineRaw   string // last config JSON passed to create/updateConfig
	socksPort   int
	udpgwPort   int
	httpBridge  *httpSocksBridge
	tun         *tunManager
}

func newServer(out io.Writer) *server {
	return &server{out: bufio.NewWriter(out), tun: newTunManager()}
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

// configPorts extracts the SOCKS/UDPGW ports from a raw engine config so the
// HTTP bridge and the TUN manager can be aligned with the engine.
func configPorts(raw string) (socksPort, udpgwPort int) {
	socksPort, udpgwPort = 10808, 7300
	var probe struct {
		SocksPort int `json:"socksPort"`
		UdpGwPort int `json:"udpgwPort"`
	}
	if err := json.Unmarshal([]byte(raw), &probe); err == nil {
		if probe.SocksPort >= 1024 && probe.SocksPort <= 65535 {
			socksPort = probe.SocksPort
		}
		if probe.UdpGwPort >= 1024 && probe.UdpGwPort <= 65535 {
			udpgwPort = probe.UdpGwPort
		}
	}
	return socksPort, udpgwPort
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
		s.socksPort, s.udpgwPort = configPorts(p.ConfigJSON)
		return map[string]any{"version": core.Version()}, nil

	case "start":
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.engine == nil {
			return nil, errors.New("engine not created")
		}
		// Re-read ports from the latest stored configuration.
		s.socksPort, s.udpgwPort = configPorts(s.engineRaw)
		if err := s.engine.Start(); err != nil {
			return nil, err
		}
		if s.httpBridge != nil {
			s.httpBridge.close()
			s.httpBridge = nil
		}
		bridge, err := startHTTPBridge(s.socksPort)
		if err != nil {
			fmt.Fprintf(os.Stderr, "http bridge unavailable: %v\n", err)
		} else {
			s.httpBridge = bridge
		}
		return map[string]any{"running": true, "httpProxyPort": s.httpPort(), "httpProxyRunning": s.httpBridge != nil}, nil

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
		raw, err := s.engine.UpdateConfig(p.ConfigJSON)
		if err != nil {
			return nil, err
		}
		s.engineRaw = p.ConfigJSON
		s.socksPort, s.udpgwPort = configPorts(p.ConfigJSON)
		var report any
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			return raw, nil
		}
		return report, nil

	case "snapshot":
		if s.engine == nil {
			return json.RawMessage(`{"running":false,"clones":[]}`), nil
		}
		return json.RawMessage(s.engine.Snapshot()), nil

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
		return map[string]any{"port": s.httpPort(), "running": s.httpBridge != nil}, nil

	case "tunStart":
		var p tunRequest
		if err := json.Unmarshal([]byte(rawParams), &p); err != nil {
			return nil, err
		}
		s.opMu.Lock()
		defer s.opMu.Unlock()
		s.socksPort, s.udpgwPort = configPorts(s.engineRaw)
		if p.SocksPort == 0 {
			p.SocksPort = s.socksPort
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
	if s.socksPort <= 0 || s.socksPort >= 65535 {
		return 10809
	}
	return s.socksPort + 1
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
