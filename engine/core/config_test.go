package core

import (
	"errors"
	"testing"
	"time"
)

func TestParseConfigAppliesTransportDefaults(t *testing.T) {
	cfg, err := parseConfig(`{"clones":[]}`)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.Strategy != StrategyAdaptive {
		t.Fatalf("strategy = %q, want %q (recommended default)", cfg.Strategy, StrategyAdaptive)
	}
	if cfg.SendBufferKB != 1024 || cfg.RecvBufferKB != 4096 {
		t.Fatalf("buffers = %d/%d, want 1024/4096", cfg.SendBufferKB, cfg.RecvBufferKB)
	}
	if cfg.Cipher != "auto" {
		t.Fatalf("cipher = %q, want auto", cfg.Cipher)
	}
	if !cfg.TCPNoDelay || cfg.KCPNoDelay {
		t.Fatalf("TCPNoDelay/KCPNoDelay = %t/%t, want true/false", cfg.TCPNoDelay, cfg.KCPNoDelay)
	}
	if cfg.MaxReconnect != quarantineAfter {
		t.Fatalf("maxReconnect = %d, want %d", cfg.MaxReconnect, quarantineAfter)
	}
	if cfg.ConnectTimeoutSec != 20 {
		t.Fatalf("connectTimeoutSec = %d, want 20", cfg.ConnectTimeoutSec)
	}
	if cfg.DNSPollIntervalMs != 500 || cfg.DNSMaxPollIntervalMs != 10000 {
		t.Fatalf("poll = %d/%d, want 500/10000", cfg.DNSPollIntervalMs, cfg.DNSMaxPollIntervalMs)
	}
}

func TestParseConfigKeepsExplicitUnlimitedReconnect(t *testing.T) {
	cfg, err := parseConfig(`{"maxReconnect":0,"clones":[]}`)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.MaxReconnect != 0 {
		t.Fatalf("maxReconnect = %d, want 0 (unlimited)", cfg.MaxReconnect)
	}
}

func TestNormalizeStrategyIncludesAdaptive(t *testing.T) {
	if got := normalizeStrategy("adaptive"); got != StrategyAdaptive {
		t.Fatalf("normalizeStrategy(adaptive) = %q, want %q", got, StrategyAdaptive)
	}
}

func TestNormalizeSSHCipher(t *testing.T) {
	tests := map[string]string{
		"":                              "auto",
		"chacha20-poly1305":             "chacha20-poly1305",
		"chacha20-poly1305@openssh.com": "chacha20-poly1305",
		"aes128-gcm@openssh.com":        "aes128-gcm",
		"AES-256-GCM":                   "aes256-gcm",
		"aes256-ctr":                    "aes256-ctr",
		"unsupported-cipher":            "auto",
	}
	for input, want := range tests {
		if got := normalizeSSHCipher(input); got != want {
			t.Fatalf("normalizeSSHCipher(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestTransportFingerprintTracksGlobalBuffers(t *testing.T) {
	base := defaultConfig()
	changed := base
	changed.SendBufferKB = base.SendBufferKB + 1
	if base.transportFingerprint() == changed.transportFingerprint() {
		t.Fatal("transport fingerprint did not change when the send buffer changed")
	}
}

func TestShareDefaultsToLoopbackAndListenerFingerprintTracksShare(t *testing.T) {
	cfg, err := parseConfig(`{"clones":[]}`)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.Share.Enabled {
		t.Fatal("share must default to disabled")
	}
	if cfg.effectiveSocksHost() != "127.0.0.1" {
		t.Fatalf("effectiveSocksHost = %q, want loopback when share is off", cfg.effectiveSocksHost())
	}
	if cfg.Share.Bind != "0.0.0.0" {
		t.Fatalf("share bind default = %q, want 0.0.0.0", cfg.Share.Bind)
	}
	enabled, err := parseConfig(`{"share":{"enabled":true,"bind":"0.0.0.0","socksPort":10808,"httpPort":10809,"auth":{"mode":"userpass","username":"u","password":"p"}},"clones":[]}`)
	if err != nil {
		t.Fatalf("parseConfig share: %v", err)
	}
	if enabled.effectiveSocksHost() != "0.0.0.0" {
		t.Fatalf("effectiveSocksHost with share = %q, want 0.0.0.0", enabled.effectiveSocksHost())
	}
	if !enabled.Share.Enabled {
		t.Fatal("share enabled not parsed")
	}
	if enabled.listenerFingerprint() == cfg.listenerFingerprint() {
		t.Fatal("listener fingerprint did not change when share was enabled")
	}
	authOn, user, pass := enabled.effectiveShareAuth()
	if !authOn || user != "u" || pass != "p" {
		t.Fatalf("effectiveShareAuth = %t/%q/%q", authOn, user, pass)
	}
	if ok, _, _ := cfg.effectiveShareAuth(); ok {
		t.Fatal("auth must stay off when sharing is disabled")
	}
}

func TestResolverScorePrefersHealthyLowLatency(t *testing.T) {
	reg := newResolverRegistry()
	fast := ResolverConfig{ID: "fast", Name: "Fast", Address: "1.1.1.1:53", Type: "udp"}
	slow := ResolverConfig{ID: "slow", Name: "Slow", Address: "8.8.8.8:53", Type: "udp"}
	bad := ResolverConfig{ID: "bad", Name: "Bad", Address: "9.9.9.9:53", Type: "udp"}
	reg.recordSuccess(fast, 40*time.Millisecond)
	reg.recordSuccess(slow, 220*time.Millisecond)
	reg.recordFailure(bad, errors.New("timeout"), true)
	best := reg.pick([]ResolverConfig{bad, slow, fast}, "", nil)
	if best == nil || best.ID != "fast" {
		t.Fatalf("pick chose %+v, want fast resolver", best)
	}
	// Spread: two clones should not both prefer the same loaded resolver when
	// another healthy fallback exists.
	pool := []ResolverConfig{fast, slow}
	reg.claimResolver("c1", fast)
	second := reg.pick(pool, "c2", nil)
	if second == nil || second.ID != "slow" {
		t.Fatalf("second clone picked %+v, want spread to slow resolver", second)
	}
}

func TestAdaptiveScorePenalisesQuarantinedClone(t *testing.T) {
	healthy := &clone{cfg: CloneConfig{Weight: 1, Priority: 10}, state: StateHealthy}
	healthy.latencyMs = 100
	quarantined := &clone{cfg: CloneConfig{Weight: 1, Priority: 10}, state: StateQuarantined}
	quarantined.latencyMs = 100
	if quarantined.adaptiveScore() <= healthy.adaptiveScore() {
		t.Fatalf("quarantined score %d <= healthy score %d", quarantined.adaptiveScore(), healthy.adaptiveScore())
	}
}
