module github.com/emmaneyboy/multdnstt

go 1.27.1

require (
	github.com/refraction-networking/utls v1.8.2
	github.com/xjasonlyu/tun2socks/v2 v2.7.1-0.20261129050008-d63b0471c647
	github.com/xtaci/kcp-go/v5 v5.6.61
	github.com/xtaci/smux v1.5.50
	golang.org/x/crypto v0.59.0
	golang.org/x/net v0.62.0
	golang.org/x/sys v0.50.0
	www.bamsoftware.com/git/dnstt.git v0.0.0-00010101000000-000000000000
)

require (
	github.com/ajg/form v1.9.0 // indirect
	github.com/andybalholm/brotli v1.0.6 // indirect
	github.com/docker/go-units v0.5.0 // indirect
	github.com/flynn/noise v1.1.0 // indirect
	github.com/go-chi/chi/v5 v5.5.0 // indirect
	github.com/go-chi/cors v1.2.2 // indirect
	github.com/go-chi/render v1.0.3 // indirect
	github.com/go-gost/relay v0.7.0 // indirect
	github.com/google/btree v1.1.3 // indirect
	github.com/google/shlex v0.0.0-20191202100458-e7afc7fbc510 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/gorilla/schema v1.4.1 // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/klauspost/compress v1.17.4 // indirect
	github.com/klauspost/cpuid/v2 v2.2.6 // indirect
	github.com/klauspost/reedsolomon v1.12.0 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/tjfoc/gmsm v1.4.1 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	go.uber.org/zap v1.28.0 // indirect
	golang.org/x/exp v0.0.0-20261011100332-faecfb24eb49 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	golang.zx2c4.com/wintun v0.0.0-20230126152724-0fa3db229ce2 // indirect
	golang.zx2c4.com/wireguard v0.0.0-20261006164505-2631ce99a06f // indirect
	gvisor.dev/gvisor v0.0.0-20261010064756-cd110d9dec04 // indirect
)

// Original dnstt (bamsoftware) release 20260501 is vendored under
// ./upstream/dnstt. Keeping the upstream import path means the dns, noise and
// turbotunnel packages stay byte-compatible with www.bamsoftware.com/git/dnstt.git.
replace www.bamsoftware.com/git/dnstt.git => ./upstream/dnstt
