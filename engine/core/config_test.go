package core

import "testing"

func TestParseConfigAppliesTransportDefaults(t *testing.T) {
	cfg, err := parseConfig(`{"clones":[]}`)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.Strategy != StrategyRoundRobin {
		t.Fatalf("strategy = %q, want %q", cfg.Strategy, StrategyRoundRobin)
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
