# multdnstt PC — Implementation status & step log

Last updated: 2026-12-16
Source reference: `C:\Users\Dell\apk_android_ml\multdnstt` (Android app, Kotlin + Go)
Target: `C:\Users\Dell\apk_android_ml\multdnstt_pc` (Windows client, C# + WPF + Go sidecar)

---

## 1. Status at a glance

| Area | Status | Notes |
|---|---|---|
| Go engine copied + Windows build | ✅ Done | `go build` OK, `go test ./...` OK |
| Sidecar RPC (`multdnstt-engine.exe`) | ✅ Done | JSON-lines stdin/stdout; smoke-tested |
| HTTP→SOCKS5 bridge | ✅ Done | unit-tested with mock SOCKS (HTTP + CONNECT) |
| TUN mode implementation (tun2socks/Wintun) | ✅ Implemented, ⚠️ runtime not verified | needs elevated account + real network; unprivileged start fails gracefully |
| WPF app (all screens + dialogs) | ✅ Done | built & UI-verified via automation screenshots |
| Persistence / Android-format export-import | ✅ Done | tested |
| Profile/clone/resolver/settings operations | ✅ Done | tested + UI verified |
| Diagnostics, logs, telemetry UI | ✅ Done | UI verified (connect/disconnect with dummy profile) |
| System proxy mode | ✅ Implemented, ✅ service tested on real registry, ⚠️ full UI flow not exercised | opt-in registry test passed and restored original values |
| TUN mode (elevation relaunch, adapter/routes/DNS) | ✅ Implemented, ⚠️ not run | see §5 remaining work |
| Tray icon, close prompt, single instance | ✅ Implemented, 🟡 partially verified | app lifecycle verified; tray clicks not automated |
| Documentation | ✅ Done | README.md + this file |
| Real dnstt server end-to-end traffic | ⛔ Not verified here | needs your server/profile (see §5) |

Legend: ✅ done & verified · 🟡 implemented, partially verified · ⚠️ implemented, needs manual validation · ⛔ cannot be done in this environment

> **Phase 2 (latest)** followed this first implementation and supersedes some details
> above (dashboard redesign, removal of desktop-incompatible features, terminology,
> hashed naming, embedded sidecar, mandatory administrator rights, removal of the
> installer in favour of two single-file zip packages, GitHub Actions workflow).
> See §8 for the authoritative current status; §2–§7 are kept as the historical log.

### Phase 2 status at a glance (current)

| Area | Status | Notes |
|---|---|---|
| Dashboard redesign (Overview) | ✅ Done, UI-verified (dark) | Two-column desktop workspace, status card, traffic, tunnels, session, quick actions, endpoints |
| Terminology cleanup | ✅ Done | Tunnels/Add/Overview/More/Rotate resolver; no Android-only wording in UI |
| Desktop-incompatible features removed | ✅ Done | Split tunneling page, mapped DNS UI/settings, Android fields removed from model |
| Standardized names | ✅ Done | Tunnels/profiles: `<slug>-<10 hex>`; Wintun adapter: `multdnstt-<8 hex>`; artifacts: `multdnstt-<version>-win-x64-<variant>.zip` |
| App icon & metadata | ✅ Done | `Assets/app.ico`, exe/window/tray icon, version 1.1.0 |
| Engine + Wintun embedded in exe | ✅ Done, verified in both published variants | Extracted to `%LOCALAPPDATA%\multdnstt\engine\<version>` |
| Single-file packages | ✅ Done, both launched & connected | Standalone (~70 MB) and framework-dependent (~6.6 MB) |
| Run as administrator by default | ✅ Manifest set & verified in binary, ⚠️ UAC launch not clicked through here | `requireAdministrator`; relaunch logic removed |
| GitHub Actions workflow | ✅ Added (`.github/workflows/build.yml`), ⚠️ not run on GitHub yet | Builds engine, both packages; releases on `v*` tags; installer excluded by request |
| Tests after Phase 2 | ✅ Go tests, sidecar smoke, 6/6 C# tests pass | Naming assertions updated |

---

## 2. Step-by-step implementation log

### Step 0 — Analysis & decisions
- Read the Android project: README, `docs/ARCHITECTURE.md`, `docs/MIGRATION_DNSTT.md`,
  Kotlin models/repository/viewmodel/screens/dialogs and the Go core (`engine.go`,
  `config.go`, `clone.go`, `socks.go`, `udpgw.go`, `ping.go`, `dnsttclient/client.go`).
- Checked local toolchain: .NET SDK 10.0.404, Go 1.27.1, no GCC, Windows 11 (26200),
  network reachable (proxy.golang.org, wintun.net). User is not elevated.
- Decisions confirmed with the user:
  - implement **both** traffic modes: System proxy + full TUN/VPN;
  - reuse the **Go core as a sidecar** executable (not C DLL, not pure C# rewrite);
  - **left navigation sidebar** desktop layout.
- Verified `github.com/xjasonlyu/tun2socks/v2` and `golang.zx2c4.com/wintun` were
  available; selected tun2socks pseudo-version `v2.7.1-0.20261129050008-d63b0471c647`
  because its `engine.Start()/Stop()` return errors (v2.7.0 `Start()` called
  `log.Fatalf`, which would have killed the sidecar on any Wintun failure).

### Step 1 — Go engine + sidecar (status ✅)
Files copied unchanged from `..\multdnstt\go`: `core/` (except edits below),
`upstream/dnstt/`, `go.mod`. Added `/ added changes`:

| Item | File(s) | Status |
|---|---|---|
| Windows socket-option shim (`TCP_NODELAY`, `SO_SNDBUF`, `SO_RCVBUF`) | `engine/core/dnsttclient/sockopt_windows.go`, `sockopt_other.go`; `client.go` calls `applySocketOptions` | ✅ builds on Windows, `go test` passes |
| Interface binding hook (`IP_UNICAST_IF` / `IPV6_UNICAST_IF`) | `engine/core/bind_windows.go`, `bind_other.go`; `engine.go` (`SetBindInterface`, `control`) | ✅ compiled; runtime binding untested |
| Protected resolver passed to dnstt client + diagnostics | `engine/core/engine.go` (`dnsResolver`), `clone.go`, `ping.go` | ✅ compiled |
| `go.mod` / `go.sum` | `go mod tidy` + `go get tun2socks@v2.7.1-…`; Go directive 1.26.3 | ✅ |
| Sidecar RPC | `engine/cmd/multdnstt-engine/main.go` | ✅ smoke-test passed |
| HTTP→SOCKS5 bridge (`socksPort+1`) | `engine/cmd/multdnstt-engine/httpbridge.go` | ✅ unit tests passed |
| TUN manager (tun2socks + netsh config) | `engine/cmd/multdnstt-engine/tun.go`, `tun_windows.go`, `tun_other.go` | ⚠️ compiles; unprivileged start returns `Access is denied` cleanly; privileged run untested |
| `wintun.dll` 0.14.1 amd64 (+ license) | `engine/bin/wintun.dll`, `wintun-LICENSE.txt` | ✅ downloaded from wintun.net |
| Built sidecar | `engine/bin/multdnstt-engine.exe` (~16 MB) | ✅ |
| Smoke-test script | `engine/smoke-test.ps1` | ✅ |

RPC methods implemented in the sidecar: `version`, `create`, `start`, `stop`,
`close`, `isRunning`, `updateConfig`, `snapshot`, `resetStats`, `drainLogs`,
`ping`, `notifyNetworkChange`, `setBindInterface`, `httpProxy`, `tunStart`,
`tunStop`, `tunStatus`, `shutdown`.

TUN adapter configuration sequence (`tun_windows.go`): tun2socks creates Wintun
adapter `Multdnstt` with MTU → `netsh interface ipv4 set address name=Multdnstt
static 10.1.10.1 255.255.255.252` → DNS1/DNS2 via `set/add dnsservers` →
routes `0.0.0.0/1` and `128.0.0.0/1` (`metric=1 store=active`) → optional IPv6
address `fd00:2:fd00:1::1/64` + `::/1` and `8000::/1` → `ipconfig /flushdns`.
Stop calls `tun2socks.Stop()` (adapter removed ⇒ routes/DNS gone) and flushes DNS.

### Step 2 — WPF project, models, themes (status ✅)
- `src/MultDnstt.App/MultDnstt.App.csproj`: `net10.0-windows`, `UseWPF`,
  `UseWindowsForms` (only for `NotifyIcon`); WinForms implicit global usings
  removed via `<Using Remove="System.Windows.Forms" />` to avoid type clashes;
  copies `multdnstt-engine.exe`, `wintun.dll` to `engine\` of the output.
- `app.manifest`: `asInvoker`, PerMonitorV2 DPI, long-path aware.
- `Models/Models.cs`: `Profile`, `CloneOverrides`, `CloneSpec`, `ResolverEntry`,
  `AppSettings` (Android fields + `trafficMode`, `closeToTray`,
  `manageSystemProxy`), `AppState`, `ProfileExport`, `AppBackup`, defaults
  (10 preset resolvers identical to Android), option catalogues.
- `Models/EngineDtos.cs`: engine wire DTOs (same JSON names as Go/Android).
- `Themes/Light.xaml`, `Dark.xaml`: Material-3-style palettes ported from
  `Theme.kt` + semantic chip brushes (healthy/warn/error/info/neutral).
- `Themes/Styles.xaml`: cards, buttons, text-button, nav radio, chip radio/toggle,
  switch, input boxes, log item, dialog window style.
- `Converters/Converters.cs`: state-kind→brush, resource-key→brush, bool/equals
  visibility, two-way equals converter for radio chips, log level→brush.

### Step 3 — Services (status ✅)
| Service | File | Notes / verification |
|---|---|---|
| Repository (`%APPDATA%\MultDnstt\state.json`, atomic write, export/import helpers) | `Services/AppRepository.cs` | tested (round-trip, share strings, legacy formats) |
| engine config factory (1:1 port of `EngineConfigFactory.kt`) | `Services/EngineConfigFactory.cs` | tested (overrides, clamps, filtering, problems) |
| Sidecar process + RPC client | `Services/EngineProcess.cs` | tested live (create/start/snapshot/ping/updateConfig/stop/close) |
| Connection manager (proxy/TUN lifecycle, reconcile pass-through) | `Services/ConnectionManager.cs` | tested live in proxy mode; TUN path implemented, see §5 |
| Telemetry pump (800 ms while engine exists) | `Services/TelemetryService.cs` | tested live |
| Log ring (1500 lines, filters, export) | `Services/LogStore.cs` | tested |
| System proxy apply/restore + backup + crash recovery | `Services/SystemProxyService.cs` | registry test passed; backup file verified |
| Tray icon + context menu | `Services/TrayService.cs` | runs; interactions manual |
| Theme switching + dark title bar | `Services/ThemeManager.cs` | verified visually (dark/light) |
| Paths/JSON helpers, formatting | `Services/Paths.cs`, `Format.cs` | — |

### Step 4 — ViewModels (status ✅)
- `ViewModels/MainViewModel.cs`: state holder, live reconcile after every
  mutation, connection toggle/reconnect, UAC relaunch helper, traffic reset,
  profile/clone/resolver/settings operations, logs filters, diagnostics, profile
  export/import with merge semantics, computed row lists (`ProfileRow`,
  `CloneRow`, `ResolverRow`, `DashboardCloneRow`, `LogRowViewModel`,
  `PingCloneRow`, `PingResolverRow`) and all dashboard/sidebar formatted props.
  `LogRows` is cached and invalidated only on log/filter changes so the 800 ms
  telemetry tick does not reset ListBox scroll.
- `ViewModels/SettingsViewModel.cs`: draft editor (Tunnel + Transport + Desktop
  switches) with `TunnelDirty`/`DnsDirty`/`DraftDirty`, `ApplyTransportAsync`,
  `ApplyDnsAsync`, `Discard`, immediate theme/strategy/log-level setters,
  clamping of numeric values, sync when settings change externally.
- Fix vs Android: *Shuffle resolver* now always prefers a resolver different
  from the current preferred one (Android code could randomly re-pick the same
  one because the fallback pool contains every resolver).

### Step 5 — Views & dialogs (status ✅, UI-verified)
- `MainWindow.xaml(.cs)`: fixed dark sidebar (brand, 5 nav items, traffic-mode
  summary, connection footer with status dot/rates/Connect/Reconnect), top bar
  with Back (sub-pages) + Live logs action, page host, toast overlay.
  Window default 1180×730 clamped to `SystemParameters.WorkArea`; closing asks
  Stay/Minimize/Quit (or quits directly when *Close asks…* is off).
- Views: `DashboardView`, `ClonesView`, `ProfilesView`, `ResolversView`,
  `ToolsView`, `SplitTunnelView`, `DiagnosticsView`, `SettingsView`,
  `LogsView` — all Android screens ported; texts kept close to Android with
  PC-specific notes where behaviour differs.
- Dialogs (built in code with shared themed helpers `Dialogs/UiKit.cs`):
  `ProfileDialog` (secret fields with Show/Hide toggle, resolver chips),
  `ResolverDialog` (type chips, helper text), `CloneDialog` (profile/resolver
  chips, priority/weight, overrides), `AddCloneDialog` (profile chips + stepper
  1–20), `ImportDialog`, `ProfileExportDialog` (share string + JSON, copy JSON,
  copy share string, save JSON file), `ConfirmDialog`, `ExitPromptDialog`,
  `ClearClonesDialog` (all / per-profile filter).
- Android `OverridesDialog` was not needed separately because its fields are
  already part of `CloneDialog` (as in Android's clone editor).
- `Application`/`App.xaml.cs`: single-instance mutex (waits up to 6 s for an
  elevated relaunch to take over), composition root, stale proxy-backup
  recovery at startup, tray wiring, `--autoconnect` / `--minimized`,
  sidecar-exit handling (stops tunnel, restores proxy), unhandled exception log
  to `crash.log`, graceful shutdown (stop tunnel ≤ 9 s, restore proxy, dispose
  tray/engine, release mutex).

### Step 6 — Issues found during UI verification and fixed
| Finding | Fix |
|---|---|
| `ProfileDialog` threw `Set property 'System.Windows.Setter.Property' threw an exception … line 391` | `WindowStartupLocation` is not a DependencyProperty and cannot be in a `Style`; removed from `DialogWindow` style (set in `DialogBase` ctor). |
| Dialog title bars stayed white in dark theme | `DialogBase` now calls `ThemeManager.ApplyTitleBar(this)` on `SourceInitialized`. |
| Descriptive text in Tools/Profiles was clipped instead of wrapping | Keyed TextBlock styles (`Muted`, `Caption`, …) now use `BasedOn="{StaticResource {x:Type TextBlock}}"` so `TextWrapping="Wrap"` applies. |
| Tools page tool-card text was centered | `ButtonBase` template now honours `HorizontalContentAlignment` / `VerticalContentAlignment`; tool cards set `Left`. |
| Window bottom cut off on 1366×768 | Default size 1180×730 and clamped to `SystemParameters.WorkArea`; `MaxWidth/MaxHeight` set accordingly. |
| WinForms implicit usings clashed with WPF types (`UserControl`, `Application`, `CheckBox`…) | Removed `System.Windows.Forms`/`System.Drawing` from implicit usings; tray code uses explicit aliases. |
| Sidecar `shutdown` reply sometimes lost (process exited before flushing) | 150 ms delay before cleanup/exit in the `shutdown` handler. |
| Possible dead local system proxy if HTTP bridge port busy | Sidecar returns `httpProxyRunning`; ConnectionManager fails the connect in system-proxy mode (or warns when automatic proxy is off) instead of pointing Windows at a dead port. |

### Step 7 — Automated tests added (status ✅)
- `engine/cmd/multdnstt-engine/httpbridge_test.go`: mock SOCKS5 server; verifies
  plain HTTP proxying (origin-form rewrite, Host preservation, no
  `Proxy-Connection` leak, body round-trip) and `CONNECT` tunnelling (200
  response + bidirectional bytes); `splitHostPortDefault` cases incl. IPv6.
- `tools/SmokeTests/Program.cs` (console harness, references the app):
  1. repository round-trip + defaults;
  2. engine config factory (clamping, override precedence, resolver filtering,
     0x prefix stripping, missing-profile problems);
  3. profile export/import helpers (share strings, legacy backup, legacy config
     share string, base64 variants, garbage rejection);
  4. ViewModel operations (profiles duplicate/delete, clone spawn/naming/
     resolver distribution/reshuffle/duplicate/toggle/edit/clear, resolver CRUD
     + preset re-add, logs filter/search/clear, messages);
  5. import merge semantics (id/name collisions, resolver mapping, no duplicate
     resolvers, invalid payload messages);
  6. live engine lifecycle through `ConnectionManager` (launch prep → connect →
     snapshot → reconcile kept/restarted → telemetry pump + log drain → ping →
     resetStats → network-change nudge → stop/close) using a dummy profile on
     ports 28088/27300 and `ManageSystemProxy=false`;
  7. opt-in (`--proxy-registry`): applies real WinINET proxy settings, verifies
     registry + backup, restores and verifies original values.
- `engine/smoke-test.ps1`: sidecar RPC end-to-end on ports 18088/17300.

### Step 8 — Build tooling, solution, documentation (status ✅)
- `MultDnstt.sln` with `src/MultDnstt.App` and `tools/SmokeTests`.
- `build.ps1` (engine build + wintun fetch if missing + dotnet build; `-Configuration Release` verified).
- `README.md`, `docs/IMPLEMENTATION_STATUS.md` (this file).
- Release output verified: `src\MultDnstt.App\bin\Release\net10.0-windows\`
  contains `MultDnstt.exe`, dlls, `engine\multdnstt-engine.exe`,
  `engine\wintun.dll`, `engine\wintun-LICENSE.txt`; starts cleanly with no
  crash log.

---

## 3. Verification evidence (2026-12-16)

| Check | Result |
|---|---|
| `go vet ./core/... ./cmd/...`, `go build ./cmd/multdnstt-engine` | ✅ no errors (16,082,432-byte exe) |
| `go test ./...` in `engine/` | ✅ `cmd/multdnstt-engine`, `core`, `core/dnsttclient` ok |
| `engine/smoke-test.ps1` | ✅ version/create/start (httpProxyPort 18089)/snapshot/updateConfig (1 kept)/ping/bind/tunStatus/stop/shutdown |
| Unprivileged `tunStart` via RPC | ✅ controlled error: `tun2socks start: create tun: Error creating interface: Access is denied.`; no crash |
| `dotnet build` Debug + Release | ✅ 0 warnings, 0 errors |
| `dotnet run --project tools/SmokeTests` | ✅ 6/6 pass (run repeatedly) |
| `… -- --proxy-registry` | ✅ 7/7 pass; registry values before/after identical |
| UI automation (Windows UI Automation + screenshots): dark Dashboard (disconnected), Connect with dummy profile → Connected (2 clones, hero highlight, sidebar rates, telemetry), Disconnect, Logs page showing engine lifecycle lines, Clones page, Profiles page, Resolver page, Tools page, Settings page (dark + light), Light Dashboard, Diagnostics page, Split tunneling page, ProfileDialog, CloneDialog, ResolverDialog | ✅ rendered as expected, no crash log entries after fixes |
| Clean first-run Release start (AppData removed) | ✅ window "multdnstt" responds, no crash log |

Note: the temporary UI test state (`%APPDATA%\MultDnstt`) and test Windows
proxy changes were removed/restored before handoff.

---

## 4. Deviations / decisions vs. the original plan

1. **No separate HTTP bridge in C#** — the bridge lives in the Go sidecar
   (fewer hops, same loopback policy, unit-testable).
2. **TUN manager inside the sidecar** — embedded `tun2socks/v2` instead of a
   second process; errors propagate as RPC errors because of the pseudo-version
   chosen.
3. **Elevation approach** — the app stays `asInvoker`; pressing Connect in TUN
   mode while unelevated relaunches `MultDnstt.exe --autoconnect` via
   `ShellExecute(verb=runas)`, then exits. The new instance waits for the
   single-instance mutex and auto-connects.
4. **TUN counters** — Dashboard "Tunnel counters" reuse engine totals in TUN
   mode (all TUN traffic traverses the engine's SOCKS server) instead of
   plumbing separate tun2socks counters.
5. **Shuffle resolver** — intentionally avoids re-picking the current preferred
   resolver (Android could return the same one).
6. **Toast/snackbar, dialogs** — WPF implementation built in code (no
   MaterialDesignInXAML dependency; only built-in WPF + WinForms NotifyIcon).

---

## 5. What remains / needs manual validation

These items are implemented but could not be fully exercised in this
environment (no administrator token, no real dnstt server credentials, no
interactive clicks on tray/UAC):

1. **Real tunnel traffic** — create a profile pointing at your dnstt server and
   verify clones become `Healthy`, then browse through the tunnel in both modes.
   I only connected with a dummy profile (`t.example.com`), so clones stayed in
   `reconnecting`/`quarantined` while the engine, telemetry, logs and UI paths
   were verified.
2. **System proxy mode end-to-end** — connect with *Manage Windows system proxy*
   on, confirm `ProxyEnable=1`, `ProxyServer=127.0.0.1:10809`, browse via the
   HTTP bridge, then disconnect and confirm the original values return. (The
   registry apply/restore itself is tested; the app-level path with
   `ManageSystemProxy=true` was not clicked through.)
3. **TUN mode** — run as administrator (or press Connect and accept UAC):
   - confirm Wintun adapter `Multdnstt` appears with `10.1.10.1/30`, DNS
     servers from settings, routes `0.0.0.0/1` + `128.0.0.0/1` (and IPv6 when
     enabled);
   - confirm browsing/DNS/UDP work (UDPGW enabled on the SSH host);
   - confirm reconnect loops do not occur (engine sockets bound via
     `IP_UNICAST_IF` to the physical default interface — path is implemented
     and the best-interface lookup was added via `GetBestInterface`, but the
     actual binding behaviour was not testable without elevation);
   - confirm Disconnect/Quit removes the adapter and routes, and that
     `netsh` accepts the generated commands on your Windows build.
4. **Elevated relaunch** (`--autoconnect`) — UAC prompt → new elevated window
   auto-connects; old instance exits.
5. **Tray interactions** — context menu items (Open, Connect/Disconnect,
   Reconnect, Quit), double-click restore, tooltip rates, close-to-tray
   balloon. Code paths exist and the icon was created without errors; clicks
   were not automated.
6. **Crash recovery of system proxy** — covered by `RecoverIfNeeded` at startup;
   can be tested by killing the app while connected in proxy mode and checking
   the registry after the next launch.
7. **Mapping DNS in TUN mode** is intentionally not implemented (documented);
   TUN DNS goes through DNS1/DNS2 + udpgw.
8. **Per-app split tunneling** is intentionally not implemented (documented).

If any of 1–5 fails, the relevant logs are in **Tools → Live logs** (set Log
level to *Debug* in Settings → Tunnel → Apply) and are persisted only when
exported (Save…), plus `%APPDATA%\MultDnstt\crash.log` for UI exceptions.

---

## 6. Keeping the engine in sync with the Android project

`engine/` is a copy of `..\multdnstt\go`. If the Android Go core changes,
re-copy `core/` and `upstream/` and re-apply the small edits listed in README
(§ *Changes to the Go core*), then:

```powershell
cd engine
go mod tidy
go test ./...
go build -trimpath -ldflags "-s -w" -o bin\multdnstt-engine.exe .\cmd\multdnstt-engine
```

`cmd/multdnstt-engine`, `core/bind_*.go`, `core/dnsttclient/sockopt_*.go` and
the `go.mod` requirements (tun2socks, x/sys) are PC-only additions.

---

## 7. Quick file index

- Entry point / composition: `src/MultDnstt.App/App.xaml.cs`
- Core UI state: `src/MultDnstt.App/ViewModels/MainViewModel.cs`
- Connection logic: `src/MultDnstt.App/Services/ConnectionManager.cs`
- Sidecar protocol: `engine/cmd/multdnstt-engine/main.go`
- HTTP bridge: `engine/cmd/multdnstt-engine/httpbridge.go`
- TUN (Windows): `engine/cmd/multdnstt-engine/tun_windows.go`
- Build: `build.ps1`
- Tests: `engine/cmd/multdnstt-engine/httpbridge_test.go`, `engine/smoke-test.ps1`, `tools/SmokeTests/Program.cs`

---

## 8. Phase 2 — desktop polish, naming, packaging and CI (2026-12-16)

### 8.1 Dashboard redesign (Overview) — ✅
- Replaced the single-column card stack with a planned desktop workspace
  (`Views/DashboardView.xaml` + `DashboardView.xaml.cs`):
  - **Connection card** across the top: shield icon, status title, traffic-mode
    chip, session subtitle, `Reconnect` + `Connect/Disconnect` buttons, metadata
    row (Traffic mode, Load balancing, SOCKS5 endpoint, HTTP proxy, MTU), and a
    warning banner for incompatible settings. A subtle primary-colour border
    marks an active connection instead of the previous full-colour hero block.
  - **Left column**: *Traffic* card (three rate tiles with cumulative totals,
    connection count, reset button) and *Tunnels* card (configured tunnels with
    state chip, profile/domain or resolver/RTT, traffic or preferred resolver,
    `+1/+3/+5` quick add, Manage tunnels / Run diagnostics).
  - **Right column**: *Session* summary (active/healthy tunnels, open/total
    connections, UDP gateway pin), *Quick actions* (2×2 compact grid:
    Diagnostics, Live logs, Profiles, Settings), *Local endpoints* (SOCKS5, HTTP
    proxy, TUN adapter, privileges, mode hint).
- Overview now lists **configured tunnels while disconnected** (state `Idle` /
  `Disabled`) instead of showing an empty tunnel list until connected;
  `DashboardClones` merges persisted tunnel specs with engine snapshots.
- Sidebar footer now shows `TRAFFIC MODE`, mode name and `Balancing: <strategy>`.
- Verified with UI automation screenshots (dark overview disconnected /
  connected via published framework-dependent build, and earlier debug runs).

### 8.2 Terminology cleanup — ✅
User-facing renames (class/protocol names kept where they mirror engine/JSON):

| Before | After |
|---|---|
| Home (nav) / page title "Multdnstt" | **Overview** |
| Clones (nav, page, cards, dialogs, messages, diagnostics) | **Tunnels** / tunnel(s) |
| Spawn clones / Spawn | **Add tunnel(s)** / **Add** |
| Shuffle resolver | **Rotate resolver** |
| Tools (nav, page) | **More** |
| Ping all / Ping test | **Test all tunnels** / **Run diagnostics** |
| "UDPGW" tile, "Go core", "Windows PC" | **UDP gateway**, **Engine version**, **Application** |
| "Reveal / Hide" | **Show / Hide** |
| Copy suffix names ("X copy", "#1", "(2)") | **`<slug>-<10 hex>`** (see 8.3) |
| "Reveal/Hide" profile export wording, "drops the tunnel", etc. | Professional product wording throughout views/dialogs/messages |

Internal schema keys (`clones`, `Clones` in DTOs) remain unchanged for
compatibility with existing state files and the Go engine API.

### 8.3 Standardized naming — ✅
- **Tunnels**: new tunnels, duplicated tunnels, duplicated profiles and import
  name collisions use `<slug>-<10 lowercase hex>` (e.g. `amsterdam-a-3f9c2b1a7d`),
  generated with `RandomNumberGenerator`; duplicated tunnels strip an existing
  `-<10 hex>` suffix before generating a new one so suffixes never stack.
  Helpers live in `MainViewModel`: `Slug`, `RandomSuffix`, `BaseSessionName`,
  `SessionName`, `UniqueName`.
- **Wintun adapter**: every TUN connection requests `multdnstt-<8 hex>` from
  the sidecar (`ConnectionManager` generates it; the sidecar also generates a
  random hash name itself if none is supplied). Windows therefore never
  auto-numbers adapters as `multdnstt 1`, `multdnstt 2`, ... on reconnect. The
  physical-interface lookup ignores NICs whose name starts with `multdnstt` or
  whose description mentions Wintun.
- **Build artifacts**: lowercase product naming with version and variant:
  `multdnstt-<version>-win-x64-standalone.zip`,
  `multdnstt-<version>-win-x64-framework-dependent.zip`, executable
  `multdnstt.exe`. Version bumped to **1.1.0** (csproj `<Version>`, assembly,
  window/about text read `AppPaths.DisplayVersion`).

### 8.4 Removal of desktop-incompatible features — ✅
- Deleted `Views/SplitTunnelView.xaml(.cs)`; removed its page host entry,
  navigation key, `SplitModeLabel`, dashboard button, More-page entry and
  GoBack handling.
- Removed `MappedDns`, `SplitMode`, `BypassPackages`, `AllowedPackages` from
  `AppSettings`, `MappedDns` from `SettingsViewModel`/Settings UI and
  `Options.SplitModes`. Engine config now always sends `mappedDns: false`
  (hostnames are resolved remotely over SSH in proxy mode; DNS1/DNS2 via the
  tunnel in TUN mode).
- Removed Android/hev-socks5-tunnel wording from settings, about cards, README
  and messages. Old Android state files still load (unknown JSON fields are
  ignored by `System.Text.Json`).

### 8.5 Icon, metadata and embedded sidecar — ✅
- Generated multi-size `Assets/app.ico` (16–256 px, PNG-compressed entries) with
  a teal gradient rounded tile, white "M" monogram and accent dot. Used as
  application icon, window icon, dialog icon (inherited from owner), tray icon
  (loaded from WPF resources, drawing fallback retained) and exe icon.
- `MultDnstt.App.csproj`: `AssemblyName=multdnstt`, `Version=1.1.0`,
  `Product/Company=multdnstt`, `Description`, `ApplicationIcon`; embeds
  `multdnstt-engine.exe` and `wintun.dll` as manifest resources.
- `AppPaths` (`Services/Paths.cs`): app data now `%APPDATA%\multdnstt`; engine
  extraction to `%LOCALAPPDATA%\multdnstt\engine\<version>\` (size-checked,
  atomic move); `DisplayVersion` from assembly version.
- Publish settings: `IncludeNativeLibrariesForSelfExtract`, conditional
  `EnableCompressionInSingleFile` for self-contained, embedded PDB.

### 8.6 Run as administrator by default — ✅ (manifest) / ⚠️ (manual UAC launch)
- `app.manifest`: `requestedExecutionLevel level="requireAdministrator"`.
  Windows prompts for elevation at every launch; both modes work immediately.
- Removed the previous "relaunch elevated with --autoconnect" code path;
  `ToggleVpnAsync` now reports a clear error if somehow not elevated. UI text
  (Overview, Settings, More, exit prompt) updated accordingly.
- Verified the `requireAdministrator` string is present in the manifest
  embedded in the published standalone executable. Launching the new binary
  through UAC was not clicked through in this non-elevated session (the UI was
  verified with the immediately preceding build; only the manifest and a few
  wording strings changed afterwards).

### 8.7 Single-file packages & GitHub Actions — ✅ (local) / ⚠️ (first CI run)
- `dotnet publish` single-file variants validated locally:
  - `multdnstt-1.1.0-win-x64-framework-dependent.zip` — 6.6 MB, single
    `multdnstt.exe`; launched, connected via automation, embedded engine
    extracted and sidecar started, exiting killed the sidecar.
  - `multdnstt-1.1.0-win-x64-standalone.zip` — 70.1 MB single exe; same test
    passed with the local `%LOCALAPPDATA%` engine cache deleted beforehand.
- `build.ps1` gained `-Package` to reproduce both packages and zips locally
  (`dist/packages/`); regular build remains engine + app.
- `.github/workflows/build.yml` added:
  - triggers: push (all branches, `v*` tags), pull request, manual dispatch;
  - `engine` job: Go setup from `engine/go.mod`, `go test ./...`, builds the
    sidecar, downloads `wintun.dll` 0.14.1 (signed) + license, uploads artifact;
  - `app` job: .NET 10 setup, downloads engine artifacts, computes version
    (`v1.1.0` → `1.1.0`; branch builds → `1.1.0-dev.<run>`), publishes both
    single-file variants, zips them with the standard names, uploads artifact
    `multdnstt-win-x64`;
  - `release` job (tags only): publishes a GitHub Release with both zips and
    generated notes (pre-release when the tag contains `-`).
- Installer/Inno Setup was removed on request; `installer/` no longer exists.
- `.gitignore` excludes `dist/`, `engine/bin/`, `src|tools/**/bin|obj`, IDE
  files. `engine/bin` is recreated by `build.ps1` or CI.
- Not yet executed on GitHub (no remote configured here); first push/tag run
  is the remaining check.

### 8.8 Tests after Phase 2 — ✅
- `engine`: `go test ./...` passes (`cmd/multdnstt-engine`, `core`,
  `core/dnsttclient`).
- `engine/smoke-test.ps1`: passes (start now also reports
  `httpProxyRunning:true`; `tunStatus` default).
- `tools/SmokeTests`: 6/6 pass; updated assertions verify
  `Slug`, `SessionName`, `BaseSessionName`, `^alpha-[0-9a-f]{10}$` tunnel
  names, duplicate/import `<base>-<10 hex>` suffixes and uniqueness.
- Temporary test data under `%APPDATA%\multdnstt` and
  `%LOCALAPPDATA%\multdnstt` was removed after verification.

### 8.9 Remaining after Phase 2
1. First launch of the `requireAdministrator` build through UAC and a quick
   visual check of the renamed pages in the elevated session.
2. First GitHub Actions run (push to a repository / tag `v1.1.0`) and
   downloading the artifacts or release assets.
3. Items from §5 that still apply: real tunnel traffic, TUN mode on a real
   network, system-proxy UI flow, tray interactions. (The "elevated relaunch"
   and "installer" items in §5 are obsolete: the app is always elevated and
   the installer was dropped by request.)

---

## 9. Phase 1 (core performance/stability) + Phase 2 (Hotshare + QR) — code complete, validation pending

> Per the user's request, no build/test commands were executed on the PC for
> this change; the items below are implemented in source and covered by
> updated/new unit/integration tests that should be run in the normal
> `build.ps1` / `go test` / `SmokeTests` flow.

### 9.1 Phase 1 — resolver scoring, adaptive balancing, UDP, diagnostics, presets
- **New `engine/core/resolvers.go`**: continuous per-resolver health registry
  (EWMA RTT, rolling success rate, timeouts, consecutive/soft failures, in-use
  load) with load-spreading `pick`, optional probe-on-connect race, background
  resolver prober (20 s normal / 8 s when degraded) and nudging of clones using
  a degraded active resolver. Resolver claims track clone usage and survive
  reconnects; snapshots expose `resolvers[]`.
- **`config.go` / `engine.go` / `clone.go`**: adaptive is now the default
  strategy; `probeOnConnect` config knob (default true); adaptive score blends
  latency, load, failures/soft failures, priority, weight, short-term
  throughput and resolver score; degraded/quarantined states are penalized;
  quarantine shortened to 30 s with one-tap `RecoverClone` RPC; keep-alive/soft
  signals remain noise-resistant. Resolver probe failures update scores and
  rotate only the affected clones.
- **UDP**: pin health checks every 3 s, keepalives every 6 s, tried-clone
  exclusion inside a send/proxy attempt, faster re-pin on degrade, snapshot
  `udpgw.health` (`healthy` / `degraded` / `unavailable` / `disabled`) and
  pinned clone state; UDP bridge remains loopback-only.
- **Diagnostics/recovery**: live resolver health rows, tunnel why/score/failure
  streak/soft failures, Recover tunnel buttons on Tunnels and Diagnostics,
  Re-probe resolvers button, `recoverClone` sidecar method; resolver metrics in
  Resolvers rows and Diagnostics.
- **Transport presets**: `Options.TransportPresets` (Balanced default, Low
  latency, Max throughput) map to existing buffer/cipher/TCP_NODELAY/KCP/
  connect-timeout/DNS-polling/probe-on-connect knobs; applied through the
  existing settings save + reconcile + transport fingerprint recycle path.
  Advanced knobs remain in Settings.
- **Windows polish**: TUN error hints/retry/rollback and wintun.dll presence
  check, clearer ConnectionManager TUN failure messages, corrupt
  `proxy_backup.json` cleanup, and listener-only fingerprint/rebind so
  share/listener changes do not recycle healthy clones.

### 9.2 Phase 2 — Hotshare + QR
- **Go core/sidecar**: config `share` block (`enabled`, `bind`, `socksPort`,
  `httpPort`, `auth{mode,username,password}`); loopback-only when off;
  `0.0.0.0`/configured bind when on; RFC 1929 SOCKS5 auth and HTTP Basic auth
  when shared (loopback HTTP without credentials stays usable by WinINET;
  tun2socks receives the same credentials via proxy URL); listener fingerprint
  triggers SOCKS/HTTP rebind only when needed; snapshot `share` reports active
  state/listen addrs/ports/auth mode; clear bind logs; secrets are not logged.
  `recoverClone` added; UDP gateway stays loopback-only.
- **WPF app**: persisted Hotshare settings in `AppSettings`; LAN IPv4 detection
  excluding Wintun/`multdnstt-*` adapters and preferring the active physical/
  Wi-Fi default-route interface; URI-escaped SOCKS/HTTP URLs; QRCoder 1.6.0
  PNG QR (ECC M) generated off the UI thread; large 220 px black-on-white QR on
  Overview with SOCKS/HTTP QR selector and copy buttons; Hotshare toggle on
  Overview and auth/apply controls in Settings; network-change debounce
  refreshes IP/URL/QR and pushes engine config via reconcile; optional
  `multdnstt Hotshare` firewall rule added while active and removed on
  disable/disconnect/exit; QR/details hidden when Hotshare is off, engine is
  down or no usable LAN IP exists.
- **Tests added/updated**: Go config/share/fingerprint/resolver-score/adaptive
  tests, HTTP bridge Basic auth test; SmokeTests include share config/URL
  escaping/preset matching assertions. Existing tests updated for the adaptive
  default and new defaults.

### 9.3 Validation to run
```powershell
cd engine; go test ./...
powershell -ExecutionPolicy Bypass -File engine\smoke-test.ps1
dotnet run --project tools\SmokeTests\SmokeTests.csproj -c Debug
# manual: Hotshare off/on LAN client SOCKS+HTTP, QR scan, auth bad/good,
# disable/stop loopback + firewall removal, network IP change refresh,
# TUN + system-proxy modes with share off/on, lossy/throttled resolver test.
```
