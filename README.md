# multdnstt — Windows desktop client

A Windows desktop client for **multi-tunnel dnstt + SSH + SOCKS5** connections,
built with **C# / WPF (.NET 10)**. It is the Windows counterpart of the Android
app of the same name and keeps the original Go engine (dnstt / KCP / smux /
Noise, DoH/DoT with uTLS, SSH, UDP gateway, SOCKS5 balancer) as a local
sidecar executable.

- Polished desktop layout with a left navigation rail: **Overview, Tunnels,
  Profiles, Resolvers, More**.
- Two traffic modes: **System proxy** (local HTTP/SOCKS5 endpoints + Windows
  proxy configuration) and **TUN / VPN** (Wintun adapter + tun2socks, all
  system IPv4 traffic).
- **Runs as administrator by default** (the executable requests elevation via
  UAC at launch), so TUN mode is available immediately.
- Single-file distribution: self-contained **standalone** build or smaller
  **framework-dependent** build (requires the .NET 10 Desktop Runtime).
- GitHub Actions workflow builds and packages both variants and publishes a
  release for `v*` tags.

> Step-by-step implementation log, verification results and remaining manual
> checks: [docs/IMPLEMENTATION_STATUS.md](docs/IMPLEMENTATION_STATUS.md)

---

## Features

### Connection modes
| Mode | How it works | Notes |
|---|---|---|
| **System proxy** | The engine exposes SOCKS5 on `127.0.0.1:10808` and an HTTP proxy bridge on `127.0.0.1:10809`. Connect points the Windows system proxy (WinINET) at the HTTP bridge and restores the previous settings on disconnect, exit or the next launch after a crash (`proxy_backup.json`). | Applications that honour the Windows proxy (browsers, Electron apps, .NET/WinHTTP apps) are routed through the tunnel. UDP requires a SOCKS5 UDP-capable client. |
| **TUN / VPN** | A per-session Wintun adapter named `multdnstt-<8 hex>` (e.g. `multdnstt-3f9c2b1a`) is created through tun2socks; address `10.1.10.1/30`, routes `0.0.0.0/1` + `128.0.0.0/1` (and IPv6 `::/1` + `8000::/1` when enabled), DNS from DNS1/DNS2. | All system IPv4 traffic is routed through the tunnel. DNS and UDP travel through the UDP gateway (keep it enabled). Removing the adapter on disconnect removes its routes and DNS configuration. |

- The hashed adapter name keeps the Windows network adapter list clean:
  reconnects never produce `multdnstt 1`, `multdnstt 2`, ... duplicates.
- Engine outbound sockets (resolver UDP/DoT/DoH, DNS lookups, diagnostics) are
  bound to the physical default interface (`IP_UNICAST_IF`) before the TUN
  routes are installed, preventing routing loops.

### Tunnels, profiles and resolvers
- Full CRUD for profiles, tunnels and resolvers, with duplicate, enable/disable,
  `+1 / +3 / +5` quick add, per-tunnel overrides, resolver pools with random
  preferred resolver distribution and **Rotate resolver**.
- Resolver presets: Cloudflare, Google, Quad9, AdGuard, GLO 1–4, Cloudflare
  DoT and Cloudflare DoH; custom UDP / DoT / DoH entries.
- **Auto-generated names are standardized** as `<slug>-<10 hex>` (for example
  `amsterdam-a-3f9c2b1a7d`), both for new tunnels and for duplicates or
  import name collisions — never `#1`, `copy 2` or `(2)`.
- Profile export/import uses the same formats as before: `multdnstt://profile/…`
  share strings, profile-export JSON, and legacy `multdnstt://config/…` backups.
  Imports merge and never remove existing profiles, tunnels, resolvers or
  settings.

### Engine features preserved
Original dnstt protocol, per-tunnel isolation and fingerprint reconcile,
resolver rotation, five load-balancing strategies, keep-alive probes, UDP
gateway pinning and failover, transport tuning (buffers, SSH cipher, KCP
low-latency mode, connect timeout, DNS polling, uTLS / standard Go TLS),
telemetry, diagnostics (RTT per tunnel and resolver) and live logs.

### Phase 1 improvements (performance, health, UDP, presets)
- **Continuous resolver scoring** in the Go core: probe RTT, rolling success
  rate, timeouts, consecutive/soft failures and in-use load. Fallback resolvers
  are probed in the background; clones spread across healthy resolvers instead
  of piling onto one throttled resolver; a degraded resolver rotates a tunnel
  away faster and recovers its score in the background. Optional probe-on-connect
  races the top resolver candidates for lower first-path latency.
- **Adaptive balancing is the recommended default**: blends latency, active
  load, recent/soft failures, priority/weight, short-term throughput and
  resolver health. Noise-resistant probes keep transport-alive signals from
  counting as hard failures.
- **Faster UDP failover**: the udpgw pin is checked every 3 s, bad/stalled
  clones are skipped within the same send, UDP health (`healthy` / `degraded` /
  `unavailable`) is visible on Overview and Diagnostics, and the local udpgw
  forwarder remains loopback-only.
- **Diagnostics & recovery**: live resolver health rows, per-tunnel score,
  failure streak/soft failures/last error, one-tap **Recover tunnel** and
  **Re-probe resolvers** actions, plus **Rotate resolver** on Tunnels.
- **Transport presets**: Balanced (default), Low latency, Max throughput map
  onto the existing buffers/cipher/KCP/timeout/DNS polling knobs and apply
  through the existing transport fingerprint/reconcile path. Advanced knobs
  remain editable in Settings.
- **Windows runtime polish**: clearer TUN/Wintun/tun2socks error messages,
  retry/rollback around adapter setup, proxy backup corruption handling and
  listener rebinding only when listener settings actually change.

### Phase 2: Hotshare + QR
- Optional **Hotshare** toggle on Overview and Settings exposes the local
  SOCKS5 (`10808`) and HTTP bridge (`10809`) listeners on the LAN while the
  tunnel is running. Off keeps both on `127.0.0.1` only.
- Optional username/password auth (SOCKS5 RFC 1929 and HTTP Basic when shared;
  loopback HTTP stays usable by the Windows system proxy; tun2socks receives
  the same credentials for TUN mode). The UDP gateway bridge (`7300`) is never
  exposed on the LAN.
- Overview shows the reachable LAN IPv4 address, copyable `socks5://` and
  `http://` URLs (URI-escaped credentials) and a 220 px high-contrast QR code
  (QRCoder, ECC level M) with a SOCKS/HTTP QR selector.
- LAN IPv4 detection excludes `multdnstt-*`/Wintun adapters and prefers the
  active default-route physical/Wi-Fi interface; network changes refresh
  addresses, URLs and QR without restarting. QR generation runs off the UI
  thread and updates the image on the UI thread.
- Optional Windows Firewall inbound rule (`multdnstt Hotshare`) is added only
  while sharing is active and removed on disable, disconnect and exit.
- Share settings are part of the listener fingerprint: `updateConfig` rebinds
  SOCKS/HTTP listeners only when bind/port/auth/share state changes and keeps
  healthy tunnels untouched. Snapshot reports `share` state/listen addresses.

### Desktop experience
- Light / Dark / System theme with a custom Material-inspired design system.
- Overview dashboard: connection status and controls, traffic rates and totals,
  configured/running tunnels, session summary, quick actions, local endpoints.
- Diagnostics, live logs (filter, search, pause, copy, save), settings editor
  with draft/apply/discard.
- Tray icon with live status and actions (open, connect/disconnect, reconnect,
  quit); close prompt *Stay / Minimize / Quit*; single-instance guard.
- Application icon (`Assets/app.ico`), window/taskbar/tray icon and file
  metadata.

### Not included (desktop-incompatible Android features)
- Per-app split tunneling (Android `VpnService` allow/deny lists).
- Mapped DNS (Android `hev-socks5-tunnel` feature); on Windows, hostnames are
  resolved remotely by the SSH server in system-proxy mode, and DNS1/DNS2 are
  used through the tunnel in TUN mode.
- Battery optimization helpers.

---

## Build locally

Requirements: Windows 10/11 x64, [.NET SDK 10](https://dotnet.microsoft.com/),
[Go 1.24+](https://go.dev/). Internet access is needed once for NuGet/Go
modules; `build.ps1` downloads `wintun.dll` 0.14.1 if it is not present.

```powershell
cd C:\Users\Dell\apk_android_ml\multdnstt_pc

# Debug build (engine + WPF app)
powershell -ExecutionPolicy Bypass -File .\build.ps1

# Single-file packages (same outputs as GitHub Actions)
powershell -ExecutionPolicy Bypass -File .\build.ps1 -Package
```

`-Package` creates:

| File | Size (approx.) | Requires |
|---|---|---|
| `dist\packages\multdnstt-1.1.0-win-x64-standalone.zip` → `multdnstt.exe` | ~70 MB | Nothing (bundles the .NET runtime) |
| `dist\packages\multdnstt-1.1.0-win-x64-framework-dependent.zip` → `multdnstt.exe` | ~6.6 MB | [.NET 10 Desktop Runtime (x64)](https://dotnet.microsoft.com/download/dotnet/10.0) |

The Go sidecar (`multdnstt-engine.exe`) and `wintun.dll` are **embedded** in
`multdnstt.exe` and extracted once to
`%LOCALAPPDATA%\multdnstt\engine\<version>\` when the engine is first needed.
Both packages are therefore a single executable; unzip and run it (accept the
UAC prompt).

Optional command-line switches: `--minimized` (start hidden in the notification
area), `--autoconnect` (connect on start).

### Project layout

```
multdnstt_pc/
├─ .github/workflows/build.yml       # CI: engine + both packages + release on v* tags
├─ MultDnstt.sln
├─ build.ps1                         # local engine + app build, optional -Package
├─ docs/IMPLEMENTATION_STATUS.md     # step log, verification, remaining checks
├─ engine/                           # Go engine (copy of the Android Go core + additions)
│  ├─ core/                          # engine logic + Windows shims (bind_*.go, sockopt_*.go)
│  ├─ upstream/dnstt/                # vendored original dnstt 20260501
│  ├─ cmd/multdnstt-engine/          # sidecar: RPC, HTTP bridge, TUN manager
│  └─ bin/                           # build output (git-ignored): multdnstt-engine.exe, wintun.dll
├─ src/MultDnstt.App/                # WPF client (MVVM)
│  ├─ Assets/app.ico
│  ├─ Models/ Services/ ViewModels/ Views/ Dialogs/ Controls/ Converters/ Themes/
│  ├─ App.xaml(.cs), MainWindow, app.manifest (requireAdministrator)
│  └─ MultDnstt.App.csproj           # AssemblyName=multdnstt, embeds engine + wintun
├─ tools/SmokeTests/                 # headless backend integration tests
└─ dist/                             # generated by -Package (git-ignored)
```

---

## GitHub Actions

`.github/workflows/build.yml` runs on every push, pull request, manual dispatch
and `v*` tag:

1. **engine** — `go test ./...`, builds `multdnstt-engine.exe`, fetches
   `wintun.dll` 0.14.1, uploads both as an internal artifact.
2. **app** — sets up .NET 10, embeds the engine artifacts and publishes both
   single-file variants:
   - `dotnet publish -c Release -r win-x64 --self-contained false -p:PublishSingleFile=true`
   - `dotnet publish -c Release -r win-x64 --self-contained true -p:PublishSingleFile=true`
   - packages them as
     `multdnstt-<version>-win-x64-framework-dependent.zip` and
     `multdnstt-<version>-win-x64-standalone.zip`
   - uploads them as the workflow artifact **multdnstt-win-x64**.
3. **release** — for `v*` tags, attaches both zip files to a GitHub Release
   with generated release notes.

Version rules: a tag `v1.1.0` produces version `1.1.0` in file names and file
metadata; branch builds produce `1.1.0-dev.<run number>` artifacts without a
release. Tags containing `-` (e.g. `v1.2.0-beta1`) are marked as pre-releases.

### Putting the project on GitHub

The folder is not a git repository yet. From `multdnstt_pc`:

```powershell
git init -b main
git add .
git commit -m "multdnstt Windows client (WPF + Go sidecar)"
git remote add origin https://github.com/<your-account>/multdnstt-pc.git
git push -u origin main
```

(Create an empty repository on GitHub first, or use `gh repo create`.) The
push triggers the workflow; download the packages from the run's **Artifacts**
section, or push a tag to publish a release:

```powershell
git tag v1.1.0
git push origin v1.1.0
```

---

## Architecture

```
WPF app (C# / .NET 10, elevated)                     Go sidecar (embedded, extracted at runtime)
┌──────────────────────────────────────┐  JSON RPC  ┌────────────────────────────────────────────────┐
│ Views (themed Material-inspired UI)  │ stdin/out  │ core.Engine (original Android logic + Phase 1) │
│ MainViewModel / SettingsViewModel    │◄──────────►│ HTTP→SOCKS5 bridge 10809 (loopback or LAN)     │
│ AppRepository → state.json           │            │ tun2socks + Wintun (TUN mode)                  │
│ TelemetryService (800 ms polling)    │            │ SOCKS5 balancer 10808 (loopback or LAN)        │
│ ConnectionManager (proxy / TUN)      │            │ UDP gateway bridge 127.0.0.1:7300 (loopback)   │
│ HotshareService / QrCodeService      │            └────────────────────────────────────────────────┘
│ SystemProxyService, TrayService      │
└──────────────────────────────────────┘
```

### Sidecar RPC
Newline-delimited JSON on stdin/stdout (stdout carries protocol frames only;
diagnostics go to stderr). Requests may run concurrently and are matched by
`id`:

```
→ {"id":1,"method":"snapshot","params":{}}
← {"id":1,"ok":true,"result":{…}}
← {"id":1,"ok":false,"error":"…"}
```

Methods: `version`, `create`, `start`, `stop`, `close`, `isRunning`,
`updateConfig`, `snapshot`, `resetStats`, `drainLogs`, `ping`,
`recoverClone`, `notifyNetworkChange`, `setBindInterface`, `httpProxy`,
`tunStart`, `tunStop`, `tunStatus`, `shutdown`.

### Changes to the Go core compared with the Android copy
| File | Change |
|---|---|
| `core/engine.go` | `SetBindInterface(index)` + interface binding in the socket `Control` hook; `dnsResolver()` helper; listener fingerprint/rebind for share settings; `RecoverClone`. |
| `core/config.go` | Adaptive default strategy, transport `probeOnConnect`, optional `share` block with listener/auth fingerprinting. |
| `core/resolvers.go` | New continuous resolver health registry, scoring/spreading selection, background prober and probe-on-connect. |
| `core/clone.go` | Resolver registry integration, adaptive score improvements, quarantine/recover, noise-resistant probe signals. |
| `core/udpgw.go` | 3 s pin health checks, fast re-pin/tried-clone exclusion, UDP health snapshot fields. |
| `core/socks.go` | Loopback-by-default/share bind support and optional RFC 1929 SOCKS5 auth. |
| `core/bind_windows.go` / `bind_other.go` | Windows `IP_UNICAST_IF` / `IPV6_UNICAST_IF`; no-op elsewhere. |
| `core/clone.go`, `core/ping.go` | Use `dnsResolver()` so name resolution uses the bound/protected sockets while TUN owns the default routes; diagnostics include resolver health/score. |
| `core/dnsttclient/client.go` + `sockopt_windows.go` / `sockopt_other.go` | Socket tuning split by platform (`golang.org/x/sys/windows` on Windows). |
| `go.mod` / `go.sum` | Adds `github.com/xjasonlyu/tun2socks/v2` (pseudo-version with error-returning API) and `golang.org/x/sys`. |
| `cmd/multdnstt-engine/*` | PC-only: RPC wrapper (`recoverClone`), bind/auth-aware HTTP bridge, Hotshare listener rebind/snapshot, TUN manager using `tun2socks` + Wintun with clearer errors. |

All other `core/` and `upstream/dnstt/` files are unchanged.

---

## Using the app

1. Launch `multdnstt.exe` and accept the UAC prompt (administrator rights are
   requested at startup).
2. **Profiles → New profile**: dnstt domain, 64-hex public key, SSH
   host/port/user and password or private key. Optionally select default
   resolvers.
3. **Resolvers**: keep or edit presets, or add custom UDP/DoT/DoH resolvers.
4. **Tunnels**: add tunnels from a profile (`+1 / +3 / +5` on Overview or
   Profiles, or **Add tunnel** on Tunnels). Each tunnel receives a name like
   `amsterdam-a-3f9c2b1a7d`.
5. **Settings → Traffic mode**: choose *System proxy* or *TUN / VPN* and Apply.
   DNS1/DNS2, MTU, IPv6, ports and transport tuning are on the same page.
6. **Overview → Connect**. The status card, session summary, tunnel list and
   traffic tiles update every 0.8 s.
7. **More** → Diagnostics, Live logs, Settings.

### Files and system changes
| Location | Purpose |
|---|---|
| `%APPDATA%\multdnstt\state.json` | Profiles, resolvers, tunnels, settings (same field names as the Android `AppState` plus `trafficMode`, `closeToTray`, `manageSystemProxy`). |
| `%APPDATA%\multdnstt\proxy_backup.json` | Previous WinINET proxy values; exists only while the system proxy is applied and is restored automatically on disconnect, exit or the next launch. |
| `%APPDATA%\multdnstt\crash.log` | Unhandled UI exceptions, if any. |
| `%LOCALAPPDATA%\multdnstt\engine\<version>\` | Extracted `multdnstt-engine.exe` and `wintun.dll`. |
| Registry (proxy mode only) | `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings` — `ProxyEnable`, `ProxyServer`, `ProxyOverride`, temporary removal of `AutoConfigURL`; all restored afterwards. |
| Network adapters (TUN mode only) | Temporary `multdnstt-<hash>` Wintun adapter, removed on disconnect/exit. |

---

## Tests

```powershell
# Go: engine core + HTTP bridge unit tests
cd engine; go test ./...
powershell -ExecutionPolicy Bypass -File engine\smoke-test.ps1          # sidecar RPC smoke test

# C#: headless backend integration tests
dotnet run --project tools\SmokeTests\SmokeTests.csproj -c Debug

# also exercises apply/restore of the current user's WinINET proxy settings:
dotnet run --project tools\SmokeTests\SmokeTests.csproj -c Debug -- --proxy-registry
```

Results and remaining manual validation items are tracked in
[docs/IMPLEMENTATION_STATUS.md](docs/IMPLEMENTATION_STATUS.md).

---

## Security notes

- The application starts without elevation and offers a **Restart as administrator** banner; elevation is required for TUN and Join link modes.
- By default SOCKS5 (`10808`), HTTP proxy (`10809`) and UDP gateway (`7300`)
  bind `127.0.0.1` only. Enabling Hotshare binds SOCKS5/HTTP to the LAN
  (`0.0.0.0`) while connected; the UDP gateway stays loopback-only. Use the
  optional username/password auth on untrusted networks and keep Hotshare off
  on public Wi-Fi.
- Credentials for Hotshare auth are stored in plain JSON in `state.json` and
  included URI-escaped in the share URLs/QR; never log or share them casually.
- Secrets (SSH passwords/keys) are stored in plain JSON in your user profile;
  profile exports include them and should be treated as sensitive.
- SSH host keys are accepted without pinning because the tunnel is already
  authenticated by the dnstt Noise public key.
