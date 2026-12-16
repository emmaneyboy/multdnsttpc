// Package dnsttclient is the in-process transport used by multdnstt to speak
// the original dnstt protocol (KCP + smux + Noise over DNS, DoT or DoH).
//
// The data-plane code is a faithful port of the official dnstt-client
// (dnstt 20260501, https://www.bamsoftware.com/software/dnstt/) from
// `dnstt-client/{dns,http,tls,utls,weightedlist}.go`. The only changes are:
//
//   - package main -> package dnsttclient, and the command-line entry point was
//     replaced by the exported Dial/OpenStream API in client.go;
//   - log.Printf calls are routed through Options.Logf so Android can show them
//     in the in-app log ring;
//   - HTTP/DoT transports and the DNS wrapper own a Close method so a clone can
//     be torn down and reconnected without leaking sockets or goroutines;
//   - VpnService socket protection and a protected resolver are threaded
//     through the dial paths;
//   - panics on impossible framing errors became returned errors.
//
// The wire format is the original dnstt protocol. There is no vaydns
// compatibility mode, record-type selection or QNAME override: original dnstt
// uses TXT queries and derives its MTU from the tunnel domain.
package dnsttclient

// UpstreamVersion is the dnstt release the transport code was taken from.
const UpstreamVersion = "20260501"
