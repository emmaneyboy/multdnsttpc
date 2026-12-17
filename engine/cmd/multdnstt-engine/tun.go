package main

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// tunRequest configures the TUN (VPN) mode of the sidecar. The WPF client
// supplies the same values the Android VpnService.Builder uses.
type tunRequest struct {
	Name          string `json:"name"`
	MTU           int    `json:"mtu"`
	SocksPort     int    `json:"socksPort"`
	DNS1          string `json:"dns1"`
	DNS2          string `json:"dns2"`
	IPv6          bool   `json:"ipv6"`
	LogLevel      string `json:"logLevel"`
	UDPTimeoutSec int    `json:"udpTimeoutSec"`
	Address       string `json:"address"`
	Address6      string `json:"address6"`
	SocksUser     string `json:"-"`
	SocksPass     string `json:"-"`

	// Link mode: tunnel into a remote SOCKS5 endpoint (for example another
	// device's Hotshare) instead of the local engine listener. No engine is
	// needed in this mode.
	RemoteHost string `json:"remoteHost"`
	RemotePort int    `json:"remotePort"`
	RemoteUser string `json:"remoteUser"`
	RemotePass string `json:"remotePass"`
	// Optional /32 host route that keeps the remote proxy off the TUN when it
	// is not on a directly connected subnet (set by the client).
	BypassIP      string `json:"bypassIp"`
	BypassGateway string `json:"bypassGateway"`
	BypassIfIndex int    `json:"bypassIfIndex"`
}

func defaultAdapterName() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		binary.LittleEndian.PutUint32(b[:], uint32(time.Now().UnixNano()))
	}
	return "multdnstt-" + hex.EncodeToString(b[:])
}

func (r *tunRequest) applyDefaults() {
	if strings.TrimSpace(r.Name) == "" {
		// Unique per-session adapter name (multdnstt-<8 hex>) so Windows never
		// appends counters such as "multdnstt 1" / "multdnstt 2" on reconnect.
		r.Name = defaultAdapterName()
	}
	if r.MTU <= 0 {
		r.MTU = 1500
	}
	if r.MTU < 1280 {
		r.MTU = 1280
	}
	if r.MTU > 8500 {
		r.MTU = 8500
	}
	if r.SocksPort <= 0 || r.SocksPort > 65535 {
		r.SocksPort = 10808
	}
	if strings.TrimSpace(r.DNS1) == "" {
		r.DNS1 = "8.8.8.8"
	}
	if strings.TrimSpace(r.DNS2) == "" {
		r.DNS2 = "8.8.4.4"
	}
	if r.LogLevel == "" {
		r.LogLevel = "info"
	}
	if r.UDPTimeoutSec <= 0 {
		r.UDPTimeoutSec = 60
	}
	if strings.TrimSpace(r.Address) == "" {
		r.Address = "10.1.10.1"
	}
	if strings.TrimSpace(r.Address6) == "" {
		r.Address6 = "fd00:2:fd00:1::1"
	}
}

type tunStatus struct {
	Running bool   `json:"running"`
	Name    string `json:"name"`
	Error   string `json:"error"`
}

type tunManager struct {
	mu      sync.Mutex
	running bool
	name    string
	lastErr string
	// bypassArgs remembers the netsh route to delete when the session stops.
	bypassArgs []string
}

func newTunManager() *tunManager { return &tunManager{} }

func (m *tunManager) status() tunStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return tunStatus{Running: m.running, Name: m.name, Error: m.lastErr}
}

func (m *tunManager) start(req tunRequest) error {
	req.applyDefaults()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		if m.name == req.Name {
			return nil
		}
		if err := m.stopPlatform(); err != nil {
			m.lastErr = err.Error()
			return err
		}
		m.running = false
	}
	if err := m.startPlatform(req); err != nil {
		m.lastErr = err.Error()
		return err
	}
	m.running = true
	m.name = req.Name
	m.lastErr = ""
	return nil
}

func (m *tunManager) stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running {
		return nil
	}
	err := m.stopPlatform()
	m.running = false
	m.name = ""
	if err != nil {
		m.lastErr = err.Error()
	}
	return err
}
