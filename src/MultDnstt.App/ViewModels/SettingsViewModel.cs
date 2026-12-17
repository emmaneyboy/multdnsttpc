using System.ComponentModel;
using System.Runtime.CompilerServices;
using MultDnstt.Models;
using MultDnstt.Services;

namespace MultDnstt.ViewModels;

/// <summary>
/// Draft editor for the Settings screen, mirroring the original app's
/// behaviour: theme, strategy and log level apply immediately while tunnel and
/// transport tuning are staged in a draft and persisted together on Apply.
/// </summary>
public sealed class SettingsViewModel : INotifyPropertyChanged
{
    private readonly MainViewModel _vm;
    private string _appliedJson = "";
    private bool _syncing;

    public event PropertyChangedEventHandler? PropertyChanged;

    public SettingsViewModel(MainViewModel vm)
    {
        _vm = vm;
        _appliedJson = Json.Serialize(vm.Settings);
        SyncFromState();
        _vm.StateChanged += OnStateChanged;
    }

    private void OnStateChanged()
    {
        var json = Json.Serialize(_vm.Settings);
        if (json != _appliedJson)
        {
            _appliedJson = json;
            SyncFromState();
        }
    }

    private void Raise([CallerMemberName] string? name = null) =>
        PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(name));

    private void RaiseAll() => PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(string.Empty));

    private bool Set<T>(ref T field, T value, [CallerMemberName] string? name = null)
    {
        if (EqualityComparer<T>.Default.Equals(field, value)) return false;
        field = value;
        Raise(name);
        if (!_syncing) RaiseDirty();
        return true;
    }

    private void RaiseDirty()
    {
        Raise(nameof(TunnelDirty));
        Raise(nameof(DnsDirty));
        Raise(nameof(HotshareDirty));
        Raise(nameof(DraftDirty));
    }

    // ------------------------------------------------------------------
    // Immediate settings (bound directly to the persisted state)
    // ------------------------------------------------------------------

    public string ThemeMode
    {
        get => _vm.Settings.ThemeMode;
        set
        {
            if (string.IsNullOrWhiteSpace(value) || value == _vm.Settings.ThemeMode) return;
            _ = SetThemeAsync(value);
        }
    }

    public string Strategy
    {
        get => _vm.Settings.Strategy;
        set
        {
            if (string.IsNullOrWhiteSpace(value) || value == _vm.Settings.Strategy) return;
            _ = SetStrategyAsync(value);
        }
    }

    public string StrategyDescription => Options.Strategy(_vm.Settings.Strategy).Description;

    public string TransportPreset => Options.MatchTransportPresetWire(_vm.Settings);
    public string TransportPresetWire
    {
        get => Options.MatchTransportPresetWire(_vm.Settings);
        set
        {
            if (string.IsNullOrWhiteSpace(value) || value == "custom" || value == TransportPreset) return;
            _ = SetTransportPresetAsync(value);
        }
    }
    public string TransportPresetLabel => Options.TransportPresetLabel(Options.MatchTransportPresetWire(_vm.Settings));

    public async Task SetTransportPresetAsync(string wire)
    {
        var p = Options.TransportPreset(wire);
        await _vm.UpdateSettingsAsync(s =>
        {
            s.TransportPreset = p.Wire;
            s.SendBufferKb = p.SendBufferKb;
            s.RecvBufferKb = p.RecvBufferKb;
            s.Cipher = p.Cipher;
            s.TcpNoDelay = p.TcpNoDelay;
            s.KcpNoDelay = p.KcpNoDelay;
            s.ConnectTimeoutSec = p.ConnectTimeoutSec;
            s.DnsPollIntervalMs = p.DnsPollIntervalMs;
            s.DnsMaxPollIntervalMs = p.DnsMaxPollIntervalMs;
            s.ProbeOnConnect = p.ProbeOnConnect;
        });
        SyncFromState();
        _vm.ShowMessage($"{p.Label} transport preset applied");
    }

    public string LogLevel
    {
        get => _vm.Settings.LogLevel;
        set
        {
            if (string.IsNullOrWhiteSpace(value) || value == _vm.Settings.LogLevel) return;
            _ = SetLogLevelAsync(value);
        }
    }

    public async Task SetThemeAsync(string wire)
    {
        await _vm.SetThemeAsync(wire);
        RaiseAll();
    }

    public async Task SetStrategyAsync(string wire)
    {
        await _vm.SetStrategyAsync(Options.Strategy(wire).Wire);
        RaiseAll();
    }

    public async Task SetLogLevelAsync(string wire)
    {
        await _vm.UpdateSettingsAsync(s => s.LogLevel = wire);
        RaiseAll();
    }

    // ------------------------------------------------------------------
    // Draft fields
    // ------------------------------------------------------------------

    private string _mtu = "1500";
    private string _socksPort = "10808";
    private string _keepAliveSeconds = "10";
    private string _keepAliveTarget = "1.1.1.1:443";
    private bool _udpgwEnabled = true;
    private string _udpgwPort = "7300";
    private bool _stickyUdp = true;
    private bool _ipv6Enabled;
    private string _utls = "default";
    private string _maxConns = "512";
    private string _sendBufferKb = "1024";
    private string _recvBufferKb = "4096";
    private string _cipher = "auto";
    private bool _tcpNoDelay = true;
    private bool _kcpNoDelay;
    private bool _compression;
    private string _connectTimeoutSec = "20";
    private string _maxReconnect = "5";
    private string _dnsPollIntervalMs = "500";
    private string _dnsMaxPollIntervalMs = "10000";
    private string _dns1 = "8.8.8.8";
    private string _dns2 = "8.8.4.4";
    private bool _autoReconnect = true;
    private bool _probeOnConnect = true;
    private string _trafficMode = "proxy";
    private bool _closeToTray = true;
    private bool _manageSystemProxy = true;
    private bool _hotshareAuthEnabled;
    private string _hotshareUsername = "";
    private string _hotsharePassword = "";

    public string Mtu { get => _mtu; set => Set(ref _mtu, value); }
    public string SocksPort { get => _socksPort; set => Set(ref _socksPort, value); }
    public string KeepAliveSeconds { get => _keepAliveSeconds; set => Set(ref _keepAliveSeconds, value); }
    public string KeepAliveTarget { get => _keepAliveTarget; set => Set(ref _keepAliveTarget, value); }
    public bool UdpgwEnabled { get => _udpgwEnabled; set => Set(ref _udpgwEnabled, value); }
    public string UdpgwPort { get => _udpgwPort; set => Set(ref _udpgwPort, value); }
    public bool StickyUdp { get => _stickyUdp; set => Set(ref _stickyUdp, value); }
    public bool Ipv6Enabled { get => _ipv6Enabled; set => Set(ref _ipv6Enabled, value); }
    public string Utls { get => _utls; set => Set(ref _utls, value); }
    public string MaxConns { get => _maxConns; set => Set(ref _maxConns, value); }
    public string SendBufferKb { get => _sendBufferKb; set => Set(ref _sendBufferKb, value); }
    public string RecvBufferKb { get => _recvBufferKb; set => Set(ref _recvBufferKb, value); }
    public string Cipher { get => _cipher; set => Set(ref _cipher, value); }
    public bool TcpNoDelay { get => _tcpNoDelay; set => Set(ref _tcpNoDelay, value); }
    public bool KcpNoDelay { get => _kcpNoDelay; set => Set(ref _kcpNoDelay, value); }
    public bool Compression { get => _compression; set => Set(ref _compression, value); }
    public string ConnectTimeoutSec { get => _connectTimeoutSec; set => Set(ref _connectTimeoutSec, value); }
    public string MaxReconnect { get => _maxReconnect; set => Set(ref _maxReconnect, value); }
    public string DnsPollIntervalMs { get => _dnsPollIntervalMs; set => Set(ref _dnsPollIntervalMs, value); }
    public string DnsMaxPollIntervalMs { get => _dnsMaxPollIntervalMs; set => Set(ref _dnsMaxPollIntervalMs, value); }
    public string Dns1 { get => _dns1; set => Set(ref _dns1, value); }
    public string Dns2 { get => _dns2; set => Set(ref _dns2, value); }
    public bool AutoReconnect { get => _autoReconnect; set => Set(ref _autoReconnect, value); }
    public bool ProbeOnConnect { get => _probeOnConnect; set => Set(ref _probeOnConnect, value); }
    public string TrafficMode { get => _trafficMode; set { if (Set(ref _trafficMode, value)) Raise(nameof(TrafficModeDescription)); } }
    public bool CloseToTray { get => _closeToTray; set => Set(ref _closeToTray, value); }
    public bool ManageSystemProxy { get => _manageSystemProxy; set => Set(ref _manageSystemProxy, value); }
    public bool HotshareAuthEnabled { get => _hotshareAuthEnabled; set => Set(ref _hotshareAuthEnabled, value); }
    public string HotshareUsername { get => _hotshareUsername; set => Set(ref _hotshareUsername, value); }
    public string HotsharePassword { get => _hotsharePassword; set => Set(ref _hotsharePassword, value); }
    public string TrafficModeDescription => Options.TrafficMode(_trafficMode).Description;

    public async Task SetUtlsAsync(string value) { Utls = value; await Task.CompletedTask; }
    public async Task SetCipherAsync(string value) { Cipher = value; await Task.CompletedTask; }
    public async Task SetTrafficModeAsync(string value) { TrafficMode = value; await Task.CompletedTask; }

    public void SyncFromState()
    {
        _syncing = true;
        try
        {
            var s = _vm.Settings;
            _mtu = s.Mtu.ToString();
            _socksPort = s.SocksPort.ToString();
            _keepAliveSeconds = s.KeepAliveSeconds.ToString();
            _keepAliveTarget = s.KeepAliveTarget;
            _udpgwEnabled = s.UdpgwEnabled;
            _udpgwPort = s.UdpgwPort.ToString();
            _stickyUdp = s.StickyUdp;
            _ipv6Enabled = s.Ipv6Enabled;
            _utls = string.IsNullOrWhiteSpace(s.Utls) ? "default" : s.Utls;
            _maxConns = s.MaxConns.ToString();
            _sendBufferKb = s.SendBufferKb.ToString();
            _recvBufferKb = s.RecvBufferKb.ToString();
            _cipher = Options.NormalizeCipher(s.Cipher);
            _tcpNoDelay = s.TcpNoDelay;
            _kcpNoDelay = s.KcpNoDelay;
            _compression = s.Compression;
            _connectTimeoutSec = s.ConnectTimeoutSec.ToString();
            _maxReconnect = s.MaxReconnect.ToString();
            _dnsPollIntervalMs = s.DnsPollIntervalMs.ToString();
            _dnsMaxPollIntervalMs = s.DnsMaxPollIntervalMs.ToString();
            _dns1 = s.Dns1;
            _dns2 = s.Dns2;
            _autoReconnect = s.AutoReconnect;
            _probeOnConnect = s.ProbeOnConnect;
            _trafficMode = s.TrafficMode == "tun" ? "tun" : "proxy";
            _closeToTray = s.CloseToTray;
            _manageSystemProxy = s.ManageSystemProxy;
            _hotshareAuthEnabled = string.Equals(s.HotshareAuthMode, "userpass", StringComparison.OrdinalIgnoreCase);
            _hotshareUsername = s.HotshareUsername ?? "";
            _hotsharePassword = s.HotsharePassword ?? "";
            _appliedJson = Json.Serialize(s);
        }
        finally
        {
            _syncing = false;
        }
        RaiseAll();
    }

    private static int ParseInt(string? text, int fallback)
    {
        return int.TryParse((text ?? "").Trim(), out var value) ? value : fallback;
    }

    private bool TunnelDirtyFields()
    {
        var s = _vm.Settings;
        return ParseInt(_mtu, s.Mtu) != s.Mtu ||
               ParseInt(_socksPort, s.SocksPort) != s.SocksPort ||
               _keepAliveSeconds.Trim() != s.KeepAliveSeconds.ToString() ||
               _keepAliveTarget.Trim() != s.KeepAliveTarget ||
               _udpgwEnabled != s.UdpgwEnabled ||
               ParseInt(_udpgwPort, s.UdpgwPort) != s.UdpgwPort ||
               _stickyUdp != s.StickyUdp ||
               _ipv6Enabled != s.Ipv6Enabled ||
               _utls != s.Utls ||
               ParseInt(_maxConns, s.MaxConns) != s.MaxConns ||
               ParseInt(_sendBufferKb, s.SendBufferKb) != s.SendBufferKb ||
               ParseInt(_recvBufferKb, s.RecvBufferKb) != s.RecvBufferKb ||
               Options.NormalizeCipher(_cipher) != Options.NormalizeCipher(s.Cipher) ||
               _tcpNoDelay != s.TcpNoDelay ||
               _kcpNoDelay != s.KcpNoDelay ||
               _compression != s.Compression ||
               ParseInt(_connectTimeoutSec, s.ConnectTimeoutSec) != s.ConnectTimeoutSec ||
               ParseInt(_maxReconnect, s.MaxReconnect) != s.MaxReconnect ||
               ParseInt(_dnsPollIntervalMs, s.DnsPollIntervalMs) != s.DnsPollIntervalMs ||
               ParseInt(_dnsMaxPollIntervalMs, s.DnsMaxPollIntervalMs) != s.DnsMaxPollIntervalMs ||
               _autoReconnect != s.AutoReconnect ||
               _probeOnConnect != s.ProbeOnConnect ||
               (_trafficMode == "tun" ? "tun" : "proxy") != s.TrafficMode ||
               _closeToTray != s.CloseToTray ||
               _manageSystemProxy != s.ManageSystemProxy;
    }

    public bool HotshareDirty
    {
        get
        {
            var s = _vm.Settings;
            var auth = string.Equals(s.HotshareAuthMode, "userpass", StringComparison.OrdinalIgnoreCase);
            return _hotshareAuthEnabled != auth ||
                   (_hotshareUsername ?? "").Trim() != (s.HotshareUsername ?? "") ||
                   (_hotsharePassword ?? "") != (s.HotsharePassword ?? "");
        }
    }

    public bool DnsDirty
    {
        get
        {
            var s = _vm.Settings;
            return _dns1.Trim() != s.Dns1 || _dns2.Trim() != s.Dns2;
        }
    }

    public bool TunnelDirty => TunnelDirtyFields();
    public bool DraftDirty => TunnelDirty || DnsDirty || HotshareDirty || _dns1 != _vm.Settings.Dns1 || _dns2 != _vm.Settings.Dns2;

    public async Task ApplyHotshareAsync()
    {
        var auth = _hotshareAuthEnabled;
        var user = (_hotshareUsername ?? "").Trim();
        var pass = _hotsharePassword ?? "";
        if (auth && (user.Length == 0 || pass.Length == 0))
        {
            _vm.ShowMessage("Enter both a username and password for Hotshare authentication, or turn auth off.");
            return;
        }
        await _vm.UpdateSettingsAsync(s =>
        {
            s.HotshareAuthMode = auth ? "userpass" : "none";
            s.HotshareUsername = user;
            s.HotsharePassword = pass;
        });
        SyncFromState();
        _vm.ShowMessage("Hotshare settings applied");
        await _vm.RefreshHotshareAfterSettingsChangeAsync();
    }

    public async Task ApplyDnsAsync()
    {
        var d1 = string.IsNullOrWhiteSpace(_dns1) ? "8.8.8.8" : _dns1.Trim();
        var d2 = string.IsNullOrWhiteSpace(_dns2) ? "8.8.4.4" : _dns2.Trim();
        await _vm.UpdateSettingsAsync(s =>
        {
            s.Dns1 = d1;
            s.Dns2 = d2;
        });
        _dns1 = d1;
        _dns2 = d2;
        _appliedJson = Json.Serialize(_vm.Settings);
        RaiseAll();
        _vm.ShowMessage("DNS settings applied (reconnect to use them)");
    }

    public async Task ApplyTransportAsync()
    {
        var s0 = _vm.Settings;
        var mtu = Math.Clamp(ParseInt(_mtu, s0.Mtu), 1280, 8500);
        var socksPort = Math.Clamp(ParseInt(_socksPort, s0.SocksPort), 1024, 65534);
        var keepAliveSeconds = Math.Clamp(ParseInt(_keepAliveSeconds, s0.KeepAliveSeconds), 10, 300);
        var udpgwPort = Math.Clamp(ParseInt(_udpgwPort, s0.UdpgwPort), 1024, 65535);
        var maxConns = Math.Clamp(ParseInt(_maxConns, s0.MaxConns), 16, 4096);
        var sendBufferKb = Math.Clamp(ParseInt(_sendBufferKb, s0.SendBufferKb), 32, 8192);
        var recvBufferKb = Math.Clamp(ParseInt(_recvBufferKb, s0.RecvBufferKb), 32, 8192);
        var connectTimeoutSec = Math.Clamp(ParseInt(_connectTimeoutSec, s0.ConnectTimeoutSec), 5, 300);
        var maxReconnect = Math.Clamp(ParseInt(_maxReconnect, s0.MaxReconnect), 0, 1000);
        var dnsPoll = Math.Clamp(ParseInt(_dnsPollIntervalMs, s0.DnsPollIntervalMs), 100, 5000);
        var dnsMaxPoll = Math.Clamp(ParseInt(_dnsMaxPollIntervalMs, s0.DnsMaxPollIntervalMs), 1000, 60000);
        if (dnsMaxPoll < dnsPoll) dnsMaxPoll = dnsPoll;
        var keepAliveTarget = string.IsNullOrWhiteSpace(_keepAliveTarget) ? "1.1.1.1:443" : _keepAliveTarget.Trim();
        var utls = _utls == "none" ? "none" : "default";
        var cipher = Options.NormalizeCipher(_cipher);
        var trafficMode = _trafficMode == "tun" ? "tun" : "proxy";

        // If the socks port changed while connected in proxy mode the HTTP
        // bridge would go stale; the next connection uses the new value.
        var socksChanged = socksPort != s0.SocksPort;
        var modeChanged = trafficMode != s0.TrafficMode;

        await _vm.UpdateSettingsAsync(s =>
        {
            s.Mtu = mtu;
            s.SocksPort = socksPort;
            s.UdpgwEnabled = _udpgwEnabled;
            s.UdpgwPort = udpgwPort;
            s.StickyUdp = _stickyUdp;
            s.Ipv6Enabled = _ipv6Enabled;
            s.KeepAliveSeconds = keepAliveSeconds;
            s.KeepAliveTarget = keepAliveTarget;
            s.Utls = utls;
            s.MaxConns = maxConns;
            s.AutoReconnect = _autoReconnect;
            s.SendBufferKb = sendBufferKb;
            s.RecvBufferKb = recvBufferKb;
            s.Cipher = cipher;
            s.Compression = _compression;
            s.TcpNoDelay = _tcpNoDelay;
            s.MaxReconnect = maxReconnect;
            s.ConnectTimeoutSec = connectTimeoutSec;
            s.KcpNoDelay = _kcpNoDelay;
            s.DnsPollIntervalMs = dnsPoll;
            s.DnsMaxPollIntervalMs = dnsMaxPoll;
            s.ProbeOnConnect = _probeOnConnect;
            s.TrafficMode = trafficMode;
            s.CloseToTray = _closeToTray;
            s.ManageSystemProxy = _manageSystemProxy;
            var probe = new AppSettings
            {
                SendBufferKb = sendBufferKb,
                RecvBufferKb = recvBufferKb,
                Cipher = cipher,
                TcpNoDelay = _tcpNoDelay,
                KcpNoDelay = _kcpNoDelay,
                ConnectTimeoutSec = connectTimeoutSec,
                DnsPollIntervalMs = dnsPoll,
                DnsMaxPollIntervalMs = dnsMaxPoll,
                ProbeOnConnect = _probeOnConnect,
            };
            s.TransportPreset = Options.MatchTransportPresetWire(probe);
        });
        SyncFromState();
        _vm.ShowMessage("Settings applied");
        if ((socksChanged || modeChanged) && _vm.Vpn.IsActive)
            _vm.ShowMessage("Reconnect to apply the new port / traffic mode");
        await _vm.RefreshHotshareAfterSettingsChangeAsync();
    }

    public void Discard() => SyncFromState();
}
