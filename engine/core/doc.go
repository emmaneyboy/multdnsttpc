// Package core is the gomobile-bindable entry point of multdnstt.
//
// It owns everything that must survive Android lifecycle churn and heavy
// traffic: original dnstt tunnel sessions per clone, SSH transports and pooled
// direct-tcpip channels, the local SOCKS5 balancer used by
// hev-socks5-tunnel, the badvpn udpgw bridge, health supervision, load
// balancing, telemetry and diagnostics.
//
// Kotlin only passes JSON configuration in and polls JSON telemetry out, so
// the JNI surface stays tiny and stable.
package core

// Version is the Go core version reported to the UI.
func Version() string {
	return "1.0.0"
}
