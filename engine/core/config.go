package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Load balancing strategies understood by the engine.
const (
	StrategyRoundRobin = "round_robin"
	StrategyLeastConn  = "least_conn"
	StrategyLatency    = "latency"
	StrategyFailover   = "failover"
	StrategyAdaptive   = "adaptive"
)

// Share authentication modes. Authentication is only enforced while LAN
// sharing is enabled; loopback-only listeners never require credentials so the
// Windows system-proxy path keeps working when sharing is off.
const (
	ShareAuthNone     = "none"
	ShareAuthUserPass = "userpass"
)

// ShareAuthConfig is the optional username/password protection for shared
// SOCKS5 and HTTP bridge listeners.
type ShareAuthConfig struct {
	Mode     string `json:"mode"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// ShareConfig controls whether the local SOCKS5/HTTP listeners stay on
// loopback or are exposed on the LAN (Hotshare).
type ShareConfig struct {
	Enabled   bool            `json:"enabled"`
	Bind      string          `json:"bind"`
	SocksPort int             `json:"socksPort"`
	HttpPort  int             `json:"httpPort"`
	Auth      ShareAuthConfig `json:"auth"`
}

// ResolverConfig is one reusable DNS resolver assigned to a clone.
type ResolverConfig struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Type    string `json:"type"` // udp | dot | doh
}

// CloneConfig is a fully resolved clone, i.e. the profile plus every override
// applied by the Kotlin layer.
type CloneConfig struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	ProfileID       string           `json:"profileId"`
	Enabled         bool             `json:"enabled"`
	Priority        int              `json:"priority"`
	Weight          int              `json:"weight"`
	Domain          string           `json:"domain"`
	PublicKey       string           `json:"publicKey"`
	SSHHost         string           `json:"sshHost"`
	SSHPort         int              `json:"sshPort"`
	SSHUser         string           `json:"sshUser"`
	SSHPassword     string           `json:"sshPassword"`
	SSHPrivateKey   string           `json:"sshPrivateKey"`
	Resolvers       []ResolverConfig `json:"resolvers"`
	KeepAliveTarget string           `json:"keepAliveTarget"`
}

// Config is the complete engine configuration.
type Config struct {
	Strategy          string `json:"strategy"`
	SocksHost         string `json:"socksHost"`
	SocksPort         int    `json:"socksPort"`
	UdpGwEnabled      bool   `json:"udpgwEnabled"`
	UdpGwPort         int    `json:"udpgwPort"`
	UdpGwRemote       string `json:"udpgwRemote"`
	StickyUDP         bool   `json:"stickyUdp"`
	MappedDns         bool   `json:"mappedDns"`
	KeepAliveSeconds  int    `json:"keepAliveSeconds"`
	KeepAliveTarget   string `json:"keepAliveTarget"`
	UTLS              string `json:"utls"` // default | none | uTLS distribution
	MaxConns          int    `json:"maxConns"`
	ConnectTimeoutSec int    `json:"connectTimeoutSec"`
	AutoReconnect     bool   `json:"autoReconnect"`
	LogLevel          string `json:"logLevel"`

	// Slow-DNS transport tuning.
	SendBufferKB         int    `json:"sendBufferKb"`
	RecvBufferKB         int    `json:"recvBufferKb"`
	Cipher               string `json:"cipher"`      // auto | chacha20-poly1305 | aes128-gcm | ...
	Compression          bool   `json:"compression"` // reserved: SSH zlib is not negotiated by the bundled client
	TCPNoDelay           bool   `json:"tcpNoDelay"`
	MaxReconnect         int    `json:"maxReconnect"` // consecutive failures before quarantine; 0 = unlimited
	KCPNoDelay           bool   `json:"kcpNoDelay"`
	DNSPollIntervalMs    int    `json:"dnsPollIntervalMs"`
	DNSMaxPollIntervalMs int    `json:"dnsMaxPollIntervalMs"`
	ProbeOnConnect       bool   `json:"probeOnConnect"`
	Share                ShareConfig `json:"share"`

	Clones []CloneConfig `json:"clones"`
}

// defaultConfig returns the values used when a field is absent from the JSON
// document. Boolean options that default to true cannot be represented by the
// zero value, so they are seeded before Unmarshal instead of in applyDefaults.
func defaultConfig() Config {
	return Config{
		Strategy:             StrategyAdaptive,
		SendBufferKB:         1024,
		RecvBufferKB:         4096,
		Cipher:               "auto",
		TCPNoDelay:           true,
		MaxReconnect:         quarantineAfter,
		ConnectTimeoutSec:    20,
		KCPNoDelay:           false,
		DNSPollIntervalMs:    500,
		DNSMaxPollIntervalMs: 10000,
		ProbeOnConnect:       true,
		Share: ShareConfig{
			Bind: "0.0.0.0",
			Auth: ShareAuthConfig{Mode: ShareAuthNone},
		},
	}
}

func (c *Config) applyDefaults() {
	if c.SocksHost == "" {
		c.SocksHost = "127.0.0.1"
	}
	if c.SocksPort <= 0 || c.SocksPort > 65535 {
		c.SocksPort = 10808
	}
	if c.UdpGwPort <= 0 || c.UdpGwPort > 65535 {
		c.UdpGwPort = 7300
	}
	if c.UdpGwRemote == "" {
		c.UdpGwRemote = "127.0.0.1:7300"
	}
	if c.KeepAliveSeconds < 10 {
		c.KeepAliveSeconds = 10
	}
	if c.KeepAliveTarget == "" || !strings.Contains(c.KeepAliveTarget, ":") {
		c.KeepAliveTarget = "1.1.1.1:443"
	}
	if strings.TrimSpace(c.UTLS) == "" {
		c.UTLS = "default"
	}
	if c.MaxConns <= 0 {
		c.MaxConns = 512
	}
	if c.ConnectTimeoutSec <= 0 {
		c.ConnectTimeoutSec = 20
	}
	c.ConnectTimeoutSec = clampInt(c.ConnectTimeoutSec, 5, 300)

	if c.SendBufferKB <= 0 {
		c.SendBufferKB = 1024
	}
	if c.RecvBufferKB <= 0 {
		c.RecvBufferKB = 4096
	}
	c.SendBufferKB = clampInt(c.SendBufferKB, 32, 8192)
	c.RecvBufferKB = clampInt(c.RecvBufferKB, 32, 8192)
	c.Cipher = normalizeSSHCipher(c.Cipher)
	if c.MaxReconnect < 0 {
		c.MaxReconnect = 0
	}
	if c.MaxReconnect > 1000 {
		c.MaxReconnect = 1000
	}
	if c.DNSPollIntervalMs <= 0 {
		c.DNSPollIntervalMs = 500
	}
	c.DNSPollIntervalMs = clampInt(c.DNSPollIntervalMs, 100, 5000)
	if c.DNSMaxPollIntervalMs <= 0 {
		c.DNSMaxPollIntervalMs = 10000
	}
	if c.DNSMaxPollIntervalMs < c.DNSPollIntervalMs {
		c.DNSMaxPollIntervalMs = c.DNSPollIntervalMs
	}
	c.DNSMaxPollIntervalMs = clampInt(c.DNSMaxPollIntervalMs, c.DNSPollIntervalMs, 60000)
	c.Share.applyDefaults(c.SocksPort)

	c.Strategy = normalizeStrategy(c.Strategy)
	c.LogLevel = normalizeLevel(c.LogLevel)
	for i := range c.Clones {
		c.Clones[i].applyDefaults()
	}
}

func (s *ShareConfig) applyDefaults(socksPort int) {
	s.Bind = strings.TrimSpace(s.Bind)
	if s.Bind == "" {
		s.Bind = "0.0.0.0"
	}
	if socksPort <= 0 || socksPort > 65535 {
		socksPort = 10808
	}
	if s.SocksPort <= 0 || s.SocksPort > 65535 {
		s.SocksPort = socksPort
	}
	if s.HttpPort <= 0 || s.HttpPort > 65535 {
		if s.SocksPort < 65535 {
			s.HttpPort = s.SocksPort + 1
		} else {
			s.HttpPort = 10809
		}
	}
	s.Auth.Mode = strings.ToLower(strings.TrimSpace(s.Auth.Mode))
	switch s.Auth.Mode {
	case "", "none", "off", "disabled":
		s.Auth.Mode = ShareAuthNone
	case "password", "token", "basic", "user-pass":
		s.Auth.Mode = ShareAuthUserPass
	}
	s.Auth.Username = strings.TrimSpace(s.Auth.Username)
}

// effectiveSocksHost returns the bind host for the SOCKS5 listener. Sharing
// disabled always means loopback only, regardless of a stale socksHost field.
func (c Config) effectiveSocksHost() string {
	if c.Share.Enabled {
		if bind := strings.TrimSpace(c.Share.Bind); bind != "" {
			return bind
		}
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

func (c Config) effectiveSocksPort() int {
	if c.Share.Enabled && c.Share.SocksPort > 0 && c.Share.SocksPort <= 65535 {
		return c.Share.SocksPort
	}
	if c.SocksPort > 0 && c.SocksPort <= 65535 {
		return c.SocksPort
	}
	return 10808
}

// effectiveShareAuth reports whether credentials are required and returns
// them. Auth is only active while sharing is enabled: loopback listeners must
// remain usable by the Windows system proxy and local apps.
func (c Config) effectiveShareAuth() (bool, string, string) {
	if !c.Share.Enabled {
		return false, "", ""
	}
	a := c.Share.Auth
	if a.Mode == "" || a.Mode == ShareAuthNone {
		return false, "", ""
	}
	if a.Username == "" && a.Password == "" {
		return false, "", ""
	}
	return true, a.Username, a.Password
}

func (c Config) shareAuthLabel() string {
	if enabled, _, _ := c.effectiveShareAuth(); enabled {
		return ShareAuthUserPass
	}
	return ShareAuthNone
}

func (c *Config) validate() error {
	seen := make(map[string]bool, len(c.Clones))
	for i := range c.Clones {
		if c.Clones[i].ID == "" {
			return fmt.Errorf("clone #%d has an empty id", i+1)
		}
		if seen[c.Clones[i].ID] {
			return fmt.Errorf("duplicate clone id %q", c.Clones[i].ID)
		}
		seen[c.Clones[i].ID] = true
	}
	if _, err := url.Parse("http://" + net.JoinHostPort(c.effectiveSocksHost(), strconv.Itoa(c.effectiveSocksPort()))); err != nil {
		return fmt.Errorf("invalid socks address: %w", err)
	}
	return nil
}

func (c *CloneConfig) applyDefaults() {
	c.ID = strings.TrimSpace(c.ID)
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		c.Name = c.ID
	}
	if c.SSHPort <= 0 || c.SSHPort > 65535 {
		c.SSHPort = 22
	}
	if c.SSHUser == "" {
		c.SSHUser = "root"
	}
	if c.Priority == 0 {
		c.Priority = 10
	}
	if c.Weight <= 0 {
		c.Weight = 1
	}
	c.Domain = strings.TrimSuffix(strings.TrimSpace(c.Domain), ".")
	c.PublicKey = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(c.PublicKey), "0x")))
	c.SSHHost = strings.TrimSpace(c.SSHHost)
	c.SSHPrivateKey = strings.ReplaceAll(c.SSHPrivateKey, "\r\n", "\n")

	out := c.Resolvers[:0]
	seen := map[string]bool{}
	for _, r := range c.Resolvers {
		r = normalizeResolver(r)
		if r.Address == "" || seen[r.Address] {
			continue
		}
		seen[r.Address] = true
		out = append(out, r)
	}
	c.Resolvers = out
}

func normalizeResolver(r ResolverConfig) ResolverConfig {
	r.Type = strings.ToLower(strings.TrimSpace(r.Type))
	if r.Type == "" {
		r.Type = "udp"
	}
	r.Address = strings.TrimSpace(r.Address)
	if r.Name == "" {
		r.Name = r.Address
	}
	switch r.Type {
	case "udp", "dot":
		if !strings.Contains(r.Address, ":") {
			if r.Type == "dot" {
				r.Address = net.JoinHostPort(r.Address, "853")
			} else {
				r.Address = net.JoinHostPort(r.Address, "53")
			}
		}
	case "doh":
		if !strings.Contains(r.Address, "://") {
			r.Address = "https://" + r.Address
		}
	}
	return r
}

func normalizeStrategy(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case StrategyLeastConn, "least_connections", "least":
		return StrategyLeastConn
	case StrategyLatency, "rtt", "latency_weighted":
		return StrategyLatency
	case StrategyFailover, "priority":
		return StrategyFailover
	case StrategyAdaptive, "smart", "auto":
		return StrategyAdaptive
	default:
		// Adaptive is the recommended default: it blends latency, load,
		// failures, weight and short-term throughput.
		return StrategyAdaptive
	}
}

func clampInt(value, min, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

// normalizeSSHCipher maps the UI wire value to the short name used in the
// engine config. Unknown values fall back to auto-selection so a stale setting
// can never break the SSH handshake.
func normalizeSSHCipher(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "chacha20-poly1305", "chacha20poly1305", "chacha20-poly1305@openssh.com":
		return "chacha20-poly1305"
	case "aes128-gcm", "aes-128-gcm", "aes128-gcm@openssh.com":
		return "aes128-gcm"
	case "aes256-gcm", "aes-256-gcm", "aes256-gcm@openssh.com":
		return "aes256-gcm"
	case "aes128-ctr", "aes-128-ctr":
		return "aes128-ctr"
	case "aes192-ctr", "aes-192-ctr":
		return "aes192-ctr"
	case "aes256-ctr", "aes-256-ctr":
		return "aes256-ctr"
	default:
		return "auto"
	}
}

func (c Config) sendBufferBytes() int { return c.SendBufferKB * 1024 }
func (c Config) recvBufferBytes() int { return c.RecvBufferKB * 1024 }

// transportFingerprint covers global options that are only read when a clone
// establishes a new session. When any of them changes, running clones must be
// recycled so the new transport tuning takes effect.
func (c Config) transportFingerprint() string {
	payload := struct {
		SendBufferKB         int
		RecvBufferKB         int
		Cipher               string
		TCPNoDelay           bool
		ConnectTimeoutSec    int
		KCPNoDelay           bool
		DNSPollIntervalMs    int
		DNSMaxPollIntervalMs int
		UTLS                 string
		ProbeOnConnect       bool
	}{
		SendBufferKB:         c.SendBufferKB,
		RecvBufferKB:         c.RecvBufferKB,
		Cipher:               c.Cipher,
		TCPNoDelay:           c.TCPNoDelay,
		ConnectTimeoutSec:    c.ConnectTimeoutSec,
		KCPNoDelay:           c.KCPNoDelay,
		DNSPollIntervalMs:    c.DNSPollIntervalMs,
		DNSMaxPollIntervalMs: c.DNSMaxPollIntervalMs,
		UTLS:                 c.UTLS,
		ProbeOnConnect:       c.ProbeOnConnect,
	}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// listenerFingerprint covers only settings that affect the local SOCKS
// listener (bind host/port and effective share auth). Share/transport changes
// that do not touch the listener keep running tunnels untouched.
func (c Config) listenerFingerprint() string {
	authEnabled, authUser, authPass := c.effectiveShareAuth()
	payload := struct {
		ShareEnabled bool
		Host         string
		Port         int
		AuthEnabled  bool
		AuthUser     string
		AuthPass     string
	}{
		ShareEnabled: c.Share.Enabled,
		Host:         c.effectiveSocksHost(),
		Port:         c.effectiveSocksPort(),
		AuthEnabled:  authEnabled,
		AuthUser:     authUser,
		AuthPass:     authPass,
	}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func normalizeLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return "debug"
	case "warn", "warning":
		return "warn"
	case "error":
		return "error"
	default:
		return "info"
	}
}

func parseConfig(raw string) (Config, error) {
	cfg := defaultConfig()
	if strings.TrimSpace(raw) == "" {
		return cfg, errors.New("empty configuration")
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("invalid configuration json: %w", err)
	}
	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// fingerprintClone returns a stable hash of everything that affects a clone's
// runtime transport. Only clones whose fingerprint changed are restarted.
func fingerprintClone(c CloneConfig) string {
	data, _ := json.Marshal(c)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c CloneConfig) effectiveKeepAlive(fallback string) string {
	t := strings.TrimSpace(c.KeepAliveTarget)
	if t == "" {
		t = fallback
	}
	if !strings.Contains(t, ":") {
		t += ":443"
	}
	return t
}

func (c CloneConfig) effectiveSSHAddr() string {
	host := c.SSHHost
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(c.SSHPort))
}

// resolverFor returns the resolver for a zero-based attempt: the first
// connection uses Resolvers[0] (the clone's preferred resolver) and later
// reconnects rotate through the remaining pool when an attempt fails.
func (c CloneConfig) resolverFor(attempt uint64) *ResolverConfig {
	if len(c.Resolvers) == 0 {
		return nil
	}
	r := c.Resolvers[int(attempt%uint64(len(c.Resolvers)))]
	return &r
}
