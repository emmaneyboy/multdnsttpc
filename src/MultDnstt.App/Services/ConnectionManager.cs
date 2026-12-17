using System.Net;
using System.Net.NetworkInformation;
using System.Net.Sockets;
using System.Security.Cryptography;
using System.Text.Json;
using MultDnstt.Models;

namespace MultDnstt.Services;

public enum VpnPhase
{
    Disconnected,
    Connecting,
    Connected,
    Error,
}

public sealed class VpnState
{
    public VpnPhase Phase { get; init; } = VpnPhase.Disconnected;
    public long Since { get; init; }
    public int CloneCount { get; init; }
    public string Message { get; init; } = "";
    public bool IsActive => Phase is VpnPhase.Connecting or VpnPhase.Connected;
}

public sealed class LaunchParams
{
    public required string EngineConfigJson { get; init; }
    public required string Mode { get; init; } // proxy | tun
    public int SocksPort { get; init; }
    public int HttpPort { get; init; }
    public int Mtu { get; init; }
    public string Dns1 { get; init; } = "8.8.8.8";
    public string Dns2 { get; init; } = "8.8.4.4";
    public bool Ipv6Enabled { get; init; }
    public bool UdpgwEnabled { get; init; }
    public string LogLevel { get; init; } = "info";
    public bool ManageSystemProxy { get; init; } = true;
    /// <summary>Link mode: tunnel into this remote SOCKS5 link (no local engine).</summary>
    public RemoteProxy? Remote { get; init; }
}

/// <summary>
/// PC equivalent of VpnController + MultDnsttVpnService: owns the engine
/// lifecycle, system-proxy switching (proxy mode) and the Wintun adapter
/// (TUN mode). State transitions are serialised with a semaphore.
/// </summary>
public sealed class ConnectionManager
{
    private readonly EngineProcess _engine;
    private readonly SystemProxyService _proxy;
    private readonly LogStore _logs;
    private readonly SemaphoreSlim _gate = new(1, 1);

    private VpnState _state = new();
    private string? _activeMode;
    private bool _proxyApplied;
    private bool _tunActive;
    private int _bindIfIndex;
    private LaunchParams? _lastLaunch;

    public bool IsElevated { get; } = WindowsElevation.IsAdministrator();
    public VpnState State => _state;
    public bool TunActive => _tunActive;
    /// <summary>The shared link in use while a link-mode session is active or starting, otherwise null.</summary>
    public RemoteProxy? ActiveRemote { get; private set; }
    /// <summary>Adapter name of the active TUN session (multdnstt-&lt;8 hex&gt;), or null.</summary>
    public string? ActiveTunAdapter { get; private set; }
    public event Action<VpnState>? StateChanged;

    public ConnectionManager(EngineProcess engine, SystemProxyService proxy, LogStore logs)
    {
        _engine = engine;
        _proxy = proxy;
        _logs = logs;
    }

    private void SetState(VpnState state)
    {
        _state = state;
        StateChanged?.Invoke(state);
    }

    public void SetError(string message)
    {
        _logs.Local("error", "vpn", "connect failed: " + message);
        SetState(new VpnState { Phase = VpnPhase.Error, Message = message });
    }

    /// <summary>
    /// Validates state and builds the launch parameters. Returns null and emits
    /// a user-facing error message when the app is not ready to connect.
    /// </summary>
    public LaunchParams? PrepareLaunch(AppState snapshot, Action<string>? notify = null)
    {
        var s = snapshot.Settings;
        var (ok, config, error) = EngineConfigFactory.Build(snapshot);
        if (!ok || config == null)
        {
            notify?.Invoke(error ?? "Invalid configuration");
            return null;
        }
        if (!snapshot.Clones.Any(c => c.Enabled))
        {
            notify?.Invoke("Enable at least one tunnel before connecting");
            return null;
        }
        var socksPort = Math.Clamp(s.SocksPort, 1024, 65534);
        var mode = s.TrafficMode == "tun" ? "tun" : "proxy";
        if (s.SocksPort > 65534)
        {
            notify?.Invoke("SOCKS port must be 1024–65534 (the HTTP bridge uses the next port)");
            return null;
        }
        return new LaunchParams
        {
            EngineConfigJson = config,
            Mode = mode,
            SocksPort = socksPort,
            HttpPort = socksPort + 1,
            Mtu = Math.Clamp(s.Mtu, 1280, 8500),
            Dns1 = string.IsNullOrWhiteSpace(s.Dns1) ? "8.8.8.8" : s.Dns1.Trim(),
            Dns2 = string.IsNullOrWhiteSpace(s.Dns2) ? "8.8.4.4" : s.Dns2.Trim(),
            Ipv6Enabled = s.Ipv6Enabled,
            UdpgwEnabled = s.UdpgwEnabled,
            LogLevel = s.LogLevel,
            ManageSystemProxy = s.ManageSystemProxy,
        };
    }

    /// <summary>
    /// Link mode: this PC becomes the VPN client for a socks5:// link shared by
    /// another device (Hotshare). Always uses the TUN adapter so every app is
    /// covered, including UDP and DNS.
    /// </summary>
    public LaunchParams? PrepareLinkLaunch(AppState snapshot, string link, Action<string>? notify = null)
    {
        if (!ProxyLink.TryParse(link, out var remote, out var error) || remote == null)
        {
            notify?.Invoke(error);
            return null;
        }
        var s = snapshot.Settings;
        return new LaunchParams
        {
            EngineConfigJson = "",
            Mode = "tun",
            Mtu = Math.Clamp(s.Mtu, 1280, 8500),
            Dns1 = string.IsNullOrWhiteSpace(s.Dns1) ? "8.8.8.8" : s.Dns1.Trim(),
            Dns2 = string.IsNullOrWhiteSpace(s.Dns2) ? "8.8.4.4" : s.Dns2.Trim(),
            Ipv6Enabled = false,
            UdpgwEnabled = true,
            LogLevel = s.LogLevel,
            ManageSystemProxy = false,
            Remote = remote,
        };
    }

    public async Task StartAsync(LaunchParams launch)
    {
        await _gate.WaitAsync().ConfigureAwait(false);
        try
        {
            if (_state.IsActive) return;
            _lastLaunch = launch;
            SetState(new VpnState { Phase = VpnPhase.Connecting });
            _logs.Local("info", "vpn", $"preparing {launch.Mode} tunnel (mtu={launch.Mtu}, socks={launch.SocksPort}, ipv6={launch.Ipv6Enabled})");
            if (launch.Mode == "tun" && !IsElevated)
            {
                Fail("TUN mode needs administrator rights. Restart the app as administrator to use it.");
                return;
            }
            _activeMode = launch.Mode;
            ActiveRemote = launch.Remote;
            _proxyApplied = false;
            _tunActive = false;
            _bindIfIndex = 0;

            try
            {
                if (launch.Remote != null)
                {
                    await StartLinkLockedAsync(launch, launch.Remote).ConfigureAwait(false);
                    return;
                }
                await _engine.CreateAsync(launch.EngineConfigJson).ConfigureAwait(false);
                _logs.Local("info", "vpn", "Go engine created");

                int httpPort = launch.HttpPort;
                if (launch.Mode == "tun")
                {
                    // Bind the engine's own outbound sockets to the physical
                    // default interface BEFORE any clone starts, otherwise the
                    // first DNS/DoH sockets would follow the TUN routes.
                    var ifIndex = FindPhysicalDefaultInterfaceIndex();
                    if (ifIndex <= 0) throw new InvalidOperationException("no active physical network interface with an IPv4 default gateway was found");
                    await _engine.SetBindInterfaceAsync(ifIndex).ConfigureAwait(false);
                    _bindIfIndex = ifIndex;
                    _logs.Local("info", "vpn", $"engine outbound sockets bound to physical interface index {ifIndex}");
                }

                var startResult = await _engine.StartEngineAsync().ConfigureAwait(false);
                var httpRunning = false;
                if (startResult.ValueKind == JsonValueKind.Object)
                {
                    if (startResult.TryGetProperty("httpProxyPort", out var hp) && hp.TryGetInt32(out var reportedPort))
                        httpPort = reportedPort;
                    if (startResult.TryGetProperty("httpProxyRunning", out var hr) && hr.ValueKind is JsonValueKind.True or JsonValueKind.False)
                        httpRunning = hr.GetBoolean();
                }
                _logs.Local("info", "vpn", $"Go engine started (socks 127.0.0.1:{launch.SocksPort}, http 127.0.0.1:{httpPort})");
                if (launch.Mode == "proxy" && !httpRunning)
                {
                    if (launch.ManageSystemProxy)
                        throw new InvalidOperationException($"local HTTP bridge could not listen on 127.0.0.1:{httpPort} (port already in use?) — change the SOCKS port in Settings");
                    _logs.Local("warn", "proxy", $"local HTTP bridge on 127.0.0.1:{httpPort} is unavailable; manual SOCKS5 still works");
                }

                if (launch.Mode == "tun")
                {
                    // A hashed adapter name per session (multdnstt-<8 hex>) keeps
                    // the Windows adapter list clean: reconnects never produce
                    // "multdnstt 1", "multdnstt 2", ... duplicates.
                    var adapterName = "multdnstt-" + Convert.ToHexString(RandomNumberGenerator.GetBytes(4)).ToLowerInvariant();
                    // Adapter name is validated by the sidecar (empty would also
                    // generate multdnstt-<hash> there).
                    var tunStatus = await _engine.TunStartAsync(new
                    {
                        name = adapterName,
                        mtu = launch.Mtu,
                        socksPort = launch.SocksPort,
                        dns1 = launch.Dns1,
                        dns2 = launch.Dns2,
                        ipv6 = launch.Ipv6Enabled,
                        logLevel = launch.LogLevel,
                        udpTimeoutSec = 60,
                        address = "10.1.10.1",
                        address6 = "fd00:2:fd00:1::1",
                    }).ConfigureAwait(false);
                    if (!tunStatus.Running)
                    {
                        var tunMsg = string.IsNullOrEmpty(tunStatus.Error) ? "TUN adapter failed to start" : tunStatus.Error;
                        throw new InvalidOperationException(DescribeTunError(tunMsg));
                    }
                    _tunActive = true;
                    ActiveTunAdapter = string.IsNullOrEmpty(tunStatus.Name) ? adapterName : tunStatus.Name;
                    _logs.Local("info", "tun", $"Wintun adapter '{ActiveTunAdapter}' attached; routes 0.0.0.0/1 + 128.0.0.0/1 via TUN");
                    if (!launch.UdpgwEnabled)
                        _logs.Local("warn", "tun", "UDP gateway is disabled: DNS and UDP traffic through the TUN will not work (TCP still works)");
                }
                else
                {
                    if (launch.ManageSystemProxy)
                    {
                        _proxyApplied = _proxy.Apply(httpPort, _logs);
                    }
                    else
                    {
                        _logs.Local("info", "proxy", "automatic Windows system proxy is disabled; configure apps manually");
                    }
                }

                var snapshot = await _engine.SnapshotAsync().ConfigureAwait(false);
                var cloneCount = snapshot.Clones.Count(c => c.Enabled);
                SetState(new VpnState
                {
                    Phase = VpnPhase.Connected,
                    Since = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                    CloneCount = cloneCount,
                });
                _logs.Local("info", "vpn", $"tunnel ready in {launch.Mode} mode ({cloneCount} tunnel{(cloneCount == 1 ? "" : "s")})");
            }
            catch (Exception ex)
            {
                await CleanupAfterFailureAsync().ConfigureAwait(false);
                Fail(launch.Mode == "tun" ? DescribeTunError(ex.Message) : ex.Message);
            }
        }
        finally
        {
            _gate.Release();
        }
    }

    private async Task StartLinkLockedAsync(LaunchParams launch, RemoteProxy remote)
    {
        // Resolve once, outside the TUN, so tun2socks never needs DNS to reach the proxy.
        var addresses = await Dns.GetHostAddressesAsync(remote.Host).ConfigureAwait(false);
        var ip = addresses.FirstOrDefault(a => a.AddressFamily == AddressFamily.InterNetwork)
            ?? throw new InvalidOperationException($"could not resolve an IPv4 address for {remote.Host}");

        var ifIndex = FindPhysicalDefaultInterfaceIndex();
        if (ifIndex <= 0) throw new InvalidOperationException("no active physical network interface with an IPv4 default gateway was found");
        var (bypassIp, gateway) = ComputeBypass(ip, ifIndex);

        var adapterName = "multdnstt-" + Convert.ToHexString(RandomNumberGenerator.GetBytes(4)).ToLowerInvariant();
        _logs.Local("info", "vpn", $"link mode: tunnelling into {ip}:{remote.Port}" + (bypassIp != null ? $" (pinned via {gateway})" : " (on-link)"));
        var tunStatus = await _engine.TunStartAsync(new
        {
            name = adapterName,
            mtu = launch.Mtu,
            dns1 = launch.Dns1,
            dns2 = launch.Dns2,
            ipv6 = false,
            logLevel = launch.LogLevel,
            udpTimeoutSec = 60,
            address = "10.1.10.1",
            address6 = "fd00:2:fd00:1::1",
            remoteHost = ip.ToString(),
            remotePort = remote.Port,
            remoteUser = remote.Username,
            remotePass = remote.Password,
            bypassIp,
            bypassGateway = gateway,
            bypassIfIndex = bypassIp != null ? ifIndex : 0,
        }).ConfigureAwait(false);
        if (!tunStatus.Running)
        {
            var msg = string.IsNullOrEmpty(tunStatus.Error) ? "TUN adapter failed to start" : tunStatus.Error;
            throw new InvalidOperationException(DescribeTunError(msg));
        }
        _tunActive = true;
        ActiveTunAdapter = string.IsNullOrEmpty(tunStatus.Name) ? adapterName : tunStatus.Name;
        SetState(new VpnState { Phase = VpnPhase.Connected, Since = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(), CloneCount = 0 });
        _logs.Local("info", "vpn", $"tunnel ready in link mode via {remote.Host}:{remote.Port}");
    }

    /// <summary>
    /// Returns a /32 pin (ip + physical gateway) when the proxy is NOT on a
    /// directly connected subnet of the physical interface; on-link proxies
    /// (the usual hotspot/LAN case) already beat the TUN's /1 routes.
    /// </summary>
    private static (string? Ip, string? Gateway) ComputeBypass(IPAddress ip, int ifIndex)
    {
        try
        {
            var nic = NetworkInterface.GetAllNetworkInterfaces().FirstOrDefault(n => SafeIndex(n) == ifIndex);
            if (nic == null) return (null, null);
            var props = nic.GetIPProperties();
            foreach (var ua in props.UnicastAddresses)
            {
                if (ua.Address.AddressFamily != AddressFamily.InterNetwork || ua.IPv4Mask == null) continue;
                var a = ua.Address.GetAddressBytes();
                var m = ua.IPv4Mask.GetAddressBytes();
                var t = ip.GetAddressBytes();
                var same = true;
                for (var i = 0; i < 4; i++) if ((a[i] & m[i]) != (t[i] & m[i])) { same = false; break; }
                if (same) return (null, null);
            }
            var gw = props.GatewayAddresses.FirstOrDefault(g =>
                g.Address.AddressFamily == AddressFamily.InterNetwork && !g.Address.Equals(IPAddress.Any));
            return gw == null ? (null, null) : (ip.ToString(), gw.Address.ToString());
        }
        catch
        {
            return (null, null);
        }
    }

    private async Task CleanupAfterFailureAsync()
    {
        if (_tunActive)
        {
            try { await _engine.TunStopAsync().ConfigureAwait(false); } catch { /* ignore */ }
            _tunActive = false;
            ActiveTunAdapter = null;
        }
        if (_bindIfIndex > 0)
        {
            try { await _engine.SetBindInterfaceAsync(0).ConfigureAwait(false); } catch { /* ignore */ }
            _bindIfIndex = 0;
        }
        if (_proxyApplied)
        {
            _proxy.Restore(_logs);
            _proxyApplied = false;
        }
        try { await _engine.StopEngineAsync().ConfigureAwait(false); } catch { /* ignore */ }
        try { await _engine.CloseEngineAsync().ConfigureAwait(false); } catch { /* ignore */ }
        _activeMode = null;
        ActiveRemote = null;
    }

    private void Fail(string message)
    {
        _logs.Local("error", "vpn", "connect failed: " + message);
        SetState(new VpnState { Phase = VpnPhase.Error, Message = message });
    }

    public async Task StopAsync()
    {
        await _gate.WaitAsync().ConfigureAwait(false);
        try
        {
            if (_state.Phase == VpnPhase.Disconnected && _activeMode == null) return;
            _logs.Local("info", "vpn", "tearing down tunnel");
            await TeardownLockedAsync().ConfigureAwait(false);
            SetState(new VpnState { Phase = VpnPhase.Disconnected });
        }
        finally
        {
            _gate.Release();
        }
    }

    private async Task TeardownLockedAsync()
    {
        if (_tunActive)
        {
            try
            {
                await _engine.TunStopAsync().ConfigureAwait(false);
                _logs.Local("info", "tun", "Wintun adapter stopped");
            }
            catch (Exception ex)
            {
                _logs.Local("warn", "tun", "TUN stop failed: " + ex.Message);
            }
            _tunActive = false;
            ActiveTunAdapter = null;
        }
        if (_bindIfIndex > 0)
        {
            try { await _engine.SetBindInterfaceAsync(0).ConfigureAwait(false); } catch { /* ignore */ }
            _bindIfIndex = 0;
        }
        if (_proxyApplied || (_activeMode == "proxy" && _proxy.HasBackup))
        {
            _proxy.Restore(_logs);
            _proxyApplied = false;
        }
        try { await _engine.StopEngineAsync().ConfigureAwait(false); } catch (Exception ex) { _logs.Local("warn", "vpn", "engine stop: " + ex.Message); }
        try { await _engine.CloseEngineAsync().ConfigureAwait(false); } catch (Exception ex) { _logs.Local("warn", "vpn", "engine close: " + ex.Message); }
        _activeMode = null;
        ActiveRemote = null;
    }

    /// <summary>Full reconnect (used by the tray/notification "Reconnect" action).</summary>
    public async Task ReconnectAsync()
    {
        LaunchParams? launch;
        await _gate.WaitAsync().ConfigureAwait(false);
        launch = _lastLaunch;
        if (launch != null)
        {
            _logs.Local("info", "vpn", "reconnect requested");
            await TeardownLockedAsync().ConfigureAwait(false);
            SetState(new VpnState { Phase = VpnPhase.Disconnected });
        }
        _gate.Release();
        if (launch != null) await StartAsync(launch).ConfigureAwait(false);
    }

    /// <summary>Applies an updated engine config while connected (non-destructive reconcile).</summary>
    public async Task<ReconcileReport?> UpdateConfigAsync(string configJson)
    {
        if (!_engine.HasEngine) return null;
        var report = await _engine.UpdateConfigAsync(configJson).ConfigureAwait(false);
        _lastLaunch = _lastLaunch == null
            ? null
            : new LaunchParams
            {
                EngineConfigJson = configJson,
                Mode = _lastLaunch.Mode,
                SocksPort = _lastLaunch.SocksPort,
                HttpPort = _lastLaunch.HttpPort,
                Mtu = _lastLaunch.Mtu,
                Dns1 = _lastLaunch.Dns1,
                Dns2 = _lastLaunch.Dns2,
                Ipv6Enabled = _lastLaunch.Ipv6Enabled,
                UdpgwEnabled = _lastLaunch.UdpgwEnabled,
                LogLevel = _lastLaunch.LogLevel,
                ManageSystemProxy = _lastLaunch.ManageSystemProxy,
                Remote = _lastLaunch.Remote,
            };
        return report;
    }

    public async Task<PingReport?> PingAsync(PingRequest request)
    {
        if (!_engine.HasEngine) return null;
        try
        {
            return await _engine.PingAsync(request).ConfigureAwait(false);
        }
        catch (Exception ex)
        {
            _logs.Local("warn", "ping", "diagnostics failed: " + ex.Message);
            return null;
        }
    }

    public async Task ResetStatsAsync()
    {
        if (_engine.HasEngine)
        {
            try { await _engine.ResetStatsAsync().ConfigureAwait(false); } catch { /* ignore */ }
        }
    }

    private static string DescribeTunError(string message)
    {
        if (string.IsNullOrWhiteSpace(message)) return "TUN adapter failed to start. Check that multdnstt is running as administrator and wintun.dll is available.";
        var lower = message.ToLowerInvariant();
        if (lower.Contains("access is denied") || lower.Contains("permission") || lower.Contains("requires elevation"))
        {
            if (!lower.Contains("administrator"))
                return message + " — multdnstt must run as administrator so Wintun can create the adapter and add routes.";
        }
        if (lower.Contains("wintun.dll"))
            return message + " — reinstall or rebuild multdnstt so the embedded wintun.dll is extracted.";
        if (lower.Contains("tun2socks") && lower.Contains("start"))
            return message + " — check that no other VPN/TUN adapter conflicts and that the Wintun driver can load.";
        return message;
    }

    public async Task RecoverCloneAsync(string cloneId)
    {
        if (!_engine.HasEngine) return;
        await _engine.RecoverCloneAsync(cloneId).ConfigureAwait(false);
        _logs.Local("info", "engine", $"recover requested for tunnel {cloneId}");
    }

    /// <summary>
    /// Re-checks the physical default-interface index while a TUN session is
    /// active (network/failover changes) so outbound engine sockets stay bound
    /// to the physical interface instead of looping back into the Wintun route.
    /// </summary>
    public async Task RefreshBindInterfaceAsync()
    {
        await _gate.WaitAsync().ConfigureAwait(false);
        try
        {
            if (!_tunActive || _activeMode != "tun" || !_engine.HasEngine) return;
            try
            {
                var newIndex = FindPhysicalDefaultInterfaceIndex();
                if (newIndex > 0 && newIndex != _bindIfIndex)
                {
                    await _engine.SetBindInterfaceAsync(newIndex).ConfigureAwait(false);
                    _bindIfIndex = newIndex;
                    _logs.Local("info", "vpn", $"engine outbound sockets rebound to physical interface index {newIndex} after network change");
                }
            }
            catch (Exception ex)
            {
                _logs.Local("warn", "vpn", "could not refresh outbound bind interface: " + ex.Message);
            }
        }
        finally
        {
            _gate.Release();
        }
    }

    public Task NotifyNetworkChangeAsync()
    {
        return _engine.HasEngine ? _engine.NotifyNetworkChangeAsync() : Task.CompletedTask;
    }

    [System.Runtime.InteropServices.DllImport("iphlpapi.dll")]
    private static extern uint GetBestInterface(uint destAddr, out uint bestIfIndex);

    /// <summary>Finds the index of the active non-tunnel interface that owns the IPv4 default route.</summary>
    public static int FindPhysicalDefaultInterfaceIndex()
    {
        try
        {
            // Ask the routing table which interface reaches a public IPv4 address.
            var dest = BitConverter.ToUInt32(new byte[] { 8, 8, 8, 8 }, 0);
            if (GetBestInterface(dest, out var bestIndex) == 0 && bestIndex > 0 && bestIndex <= int.MaxValue)
            {
                var candidate = NetworkInterface.GetAllNetworkInterfaces()
                    .FirstOrDefault(n => n.OperationalStatus == OperationalStatus.Up && SafeIndex(n) == (int)bestIndex);
                if (candidate != null && IsPhysicalCandidate(candidate))
                    return (int)bestIndex;
            }
        }
        catch
        {
            // Fall through to the enumeration heuristic.
        }

        try
        {
            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                if (!IsPhysicalCandidate(nic)) continue;
                IPInterfaceProperties props;
                try { props = nic.GetIPProperties(); } catch { continue; }
                var hasV4Gateway = props.GatewayAddresses.Any(g =>
                    g.Address.AddressFamily == AddressFamily.InterNetwork && !g.Address.Equals(System.Net.IPAddress.Any));
                if (!hasV4Gateway) continue;
                var index = SafeIndex(nic);
                if (index > 0) return index;
            }
            return 0;
        }
        catch
        {
            return 0;
        }
    }

    private static int SafeIndex(NetworkInterface nic)
    {
        try { return nic.GetIPProperties().GetIPv4Properties()?.Index ?? 0; }
        catch { return 0; }
    }

    private static bool IsPhysicalCandidate(NetworkInterface nic)
    {
        if (nic.OperationalStatus != OperationalStatus.Up) return false;
        if (nic.NetworkInterfaceType is NetworkInterfaceType.Loopback or NetworkInterfaceType.Tunnel) return false;
        // Exclude our own Wintun adapters (old fixed name or multdnstt-<hash>).
        if (nic.Name.StartsWith("multdnstt", StringComparison.OrdinalIgnoreCase)) return false;
        if (nic.Description.Contains("Wintun", StringComparison.OrdinalIgnoreCase)) return false;
        return true;
    }
}

public static class WindowsElevation
{
    public static bool IsAdministrator()
    {
        try
        {
            using var identity = System.Security.Principal.WindowsIdentity.GetCurrent();
            var principal = new System.Security.Principal.WindowsPrincipal(identity);
            return principal.IsInRole(System.Security.Principal.WindowsBuiltInRole.Administrator);
        }
        catch
        {
            return false;
        }
    }

    /// <summary>Relaunches the app through UAC; optionally auto-connects once elevated.</summary>
    public static void StartElevated(bool autoConnect)
    {
        var exe = Environment.ProcessPath;
        if (string.IsNullOrWhiteSpace(exe))
            throw new InvalidOperationException("Could not determine the multdnstt executable path");
        var psi = new System.Diagnostics.ProcessStartInfo
        {
            FileName = exe,
            UseShellExecute = true,
            Verb = "runas",
        };
        if (autoConnect) psi.Arguments = "--autoconnect";
        System.Diagnostics.Process.Start(psi);
    }
}
