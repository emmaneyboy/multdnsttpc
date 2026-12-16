using System.Text.Json.Serialization;

namespace MultDnstt.Models;

public static class Ids
{
    public static string NewId() => Guid.NewGuid().ToString();
}

/// <summary>A reusable dnstt + SSH endpoint definition. Mirrors Android's Profile.</summary>
public sealed class Profile
{
    public string Id { get; set; } = Ids.NewId();
    public string Name { get; set; } = "";
    public string Domain { get; set; } = "";
    public string PublicKey { get; set; } = "";
    public string SshHost { get; set; } = "";
    public int SshPort { get; set; } = 22;
    public string SshUser { get; set; } = "root";
    public string SshPassword { get; set; } = "";
    public string SshPrivateKey { get; set; } = "";
    public string KeepAliveTarget { get; set; } = "";
    public string Notes { get; set; } = "";
    public List<string> ResolverIds { get; set; } = new();
    public long CreatedAt { get; set; } = NowMs();

    public static long NowMs() => DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();

    public Profile Clone() => new()
    {
        Id = Id,
        Name = Name,
        Domain = Domain,
        PublicKey = PublicKey,
        SshHost = SshHost,
        SshPort = SshPort,
        SshUser = SshUser,
        SshPassword = SshPassword,
        SshPrivateKey = SshPrivateKey,
        KeepAliveTarget = KeepAliveTarget,
        Notes = Notes,
        ResolverIds = new List<string>(ResolverIds),
        CreatedAt = CreatedAt,
    };
}

/// <summary>Optional per-clone overrides applied on top of the parent profile.</summary>
public sealed class CloneOverrides
{
    public string Domain { get; set; } = "";
    public string PublicKey { get; set; } = "";
    public string SshHost { get; set; } = "";
    public int SshPort { get; set; } = 0;
    public string SshUser { get; set; } = "";
    public string SshPassword { get; set; } = "";
    public string SshPrivateKey { get; set; } = "";
    public string KeepAliveTarget { get; set; } = "";

    public bool IsEmpty() =>
        string.IsNullOrEmpty(Domain) && string.IsNullOrEmpty(PublicKey) && string.IsNullOrEmpty(SshHost) &&
        SshPort == 0 && string.IsNullOrEmpty(SshUser) && string.IsNullOrEmpty(SshPassword) &&
        string.IsNullOrEmpty(SshPrivateKey) && string.IsNullOrEmpty(KeepAliveTarget);

    public CloneOverrides Clone() => (CloneOverrides)MemberwiseClone();
}

/// <summary>One running (or disabled) clone instance.</summary>
public sealed class CloneSpec
{
    public string Id { get; set; } = Ids.NewId();
    public string Name { get; set; } = "";
    public string ProfileId { get; set; } = "";
    public List<string> ResolverIds { get; set; } = new();
    public bool Enabled { get; set; } = true;
    public int Priority { get; set; } = 10;
    public int Weight { get; set; } = 1;
    public CloneOverrides Overrides { get; set; } = new();
    public long CreatedAt { get; set; } = Profile.NowMs();

    public CloneSpec Clone() => new()
    {
        Id = Id,
        Name = Name,
        ProfileId = ProfileId,
        ResolverIds = new List<string>(ResolverIds),
        Enabled = Enabled,
        Priority = Priority,
        Weight = Weight,
        Overrides = Overrides.Clone(),
        CreatedAt = CreatedAt,
    };
}

public sealed class ResolverEntry
{
    public string Id { get; set; } = Ids.NewId();
    public string Name { get; set; } = "";
    public string Address { get; set; } = "";
    /// <summary>udp | dot | doh</summary>
    public string Type { get; set; } = "udp";
    public bool Enabled { get; set; } = true;
    public bool Preset { get; set; } = false;

    public ResolverEntry Clone() => new()
    {
        Id = Id, Name = Name, Address = Address, Type = Type, Enabled = Enabled, Preset = Preset,
    };
}

/// <summary>All persisted app preferences. Field names match Android's AppSettings JSON.</summary>
public sealed class AppSettings
{
    public string ThemeMode { get; set; } = "system";
    public string Strategy { get; set; } = "round_robin";
    public int Mtu { get; set; } = 1500;
    public int SocksPort { get; set; } = 10808;
    public bool UdpgwEnabled { get; set; } = true;
    public int UdpgwPort { get; set; } = 7300;
    public bool StickyUdp { get; set; } = true;
    public bool Ipv6Enabled { get; set; } = false;
    public int KeepAliveSeconds { get; set; } = 10;
    public string KeepAliveTarget { get; set; } = "1.1.1.1:443";
    public string Dns1 { get; set; } = "8.8.8.8";
    public string Dns2 { get; set; } = "8.8.4.4";
    /// <summary>dnstt TLS camouflage for DoH/DoT: "default" (uTLS) or "none" (Go TLS).</summary>
    public string Utls { get; set; } = "default";
    public string LogLevel { get; set; } = "info";
    public int MaxConns { get; set; } = 512;
    public bool AutoReconnect { get; set; } = true;
    public int SendBufferKb { get; set; } = 1024;
    public int RecvBufferKb { get; set; } = 4096;
    public string Cipher { get; set; } = "auto";
    public bool Compression { get; set; } = false;
    public bool TcpNoDelay { get; set; } = true;
    public int MaxReconnect { get; set; } = 5;
    public int ConnectTimeoutSec { get; set; } = 20;
    public bool KcpNoDelay { get; set; } = false;
    public int DnsPollIntervalMs { get; set; } = 500;
    public int DnsMaxPollIntervalMs { get; set; } = 10000;

    // ------------------------------------------------------------------
    // Windows-only settings (unknown JSON fields from other clients are ignored)
    // ------------------------------------------------------------------
    public string TrafficMode { get; set; } = "proxy";
    /// <summary>Minimize to the tray when the window is closed instead of asking.</summary>
    public bool CloseToTray { get; set; } = true;
    /// <summary>Keep the Windows system proxy pointed at the local HTTP bridge while connected in proxy mode.</summary>
    public bool ManageSystemProxy { get; set; } = true;

    public AppSettings Clone() => (AppSettings)MemberwiseClone();
}

public sealed class AppState
{
    public int SchemaVersion { get; set; } = 1;
    public List<Profile> Profiles { get; set; } = new();
    public List<ResolverEntry> Resolvers { get; set; } = Defaults.DefaultResolvers();
    public List<CloneSpec> Clones { get; set; } = new();
    public AppSettings Settings { get; set; } = new();
    public string? ActiveProfileId { get; set; }
}

/// <summary>Profile-only export payload (no clones, resolvers or settings).</summary>
public sealed class ProfileExport
{
    public string App { get; set; } = "multdnstt";
    public string Kind { get; set; } = "profile-export";
    public int ExportVersion { get; set; } = 1;
    public long ExportedAt { get; set; } = Profile.NowMs();
    public List<Profile> Profiles { get; set; } = new();
}

/// <summary>Legacy full-config payload, still accepted on import for compatibility.</summary>
public sealed class AppBackup
{
    public string App { get; set; } = "multdnstt";
    public int BackupVersion { get; set; } = 1;
    public long ExportedAt { get; set; } = Profile.NowMs();
    public AppState? State { get; set; }
}

/// <summary>Profiles (and legacy resolver definitions) recovered from an import payload.</summary>
public sealed class ImportedProfiles
{
    public List<Profile> Profiles { get; set; } = new();
    public List<ResolverEntry> Resolvers { get; set; } = new();
}

public static class Defaults
{
    public static List<ResolverEntry> DefaultResolvers() => new()
    {
        new() { Id = "preset-cloudflare-udp", Name = "Cloudflare", Address = "1.1.1.1:53", Type = "udp", Preset = true },
        new() { Id = "preset-google-udp", Name = "Google", Address = "8.8.8.8:53", Type = "udp", Preset = true },
        new() { Id = "preset-quad9-udp", Name = "Quad9", Address = "9.9.9.9:53", Type = "udp", Preset = true },
        new() { Id = "preset-adguard-udp", Name = "AdGuard", Address = "94.140.14.14:53", Type = "udp", Preset = true },
        new() { Id = "preset-glo-1-udp", Name = "GLO 1", Address = "10.238.56.108:53", Type = "udp", Preset = true },
        new() { Id = "preset-glo-2-udp", Name = "GLO 2", Address = "10.159.83.26:53", Type = "udp", Preset = true },
        new() { Id = "preset-glo-3-udp", Name = "GLO 3", Address = "10.159.83.25:53", Type = "udp", Preset = true },
        new() { Id = "preset-glo-4-udp", Name = "GLO 4", Address = "10.159.83.82:53", Type = "udp", Preset = true },
        new() { Id = "preset-cloudflare-dot", Name = "Cloudflare DoT", Address = "1.1.1.1:853", Type = "dot", Preset = true },
        new() { Id = "preset-cloudflare-doh", Name = "Cloudflare DoH", Address = "https://cloudflare-dns.com/dns-query", Type = "doh", Preset = true },
    };
}

// ---------------------------------------------------------------------------
// Option catalogues (ported from Models.kt enums)
// ---------------------------------------------------------------------------

public sealed record WireOption(string Wire, string Label, string Description = "");

public static class Options
{
    public static readonly IReadOnlyList<WireOption> Strategies = new[]
    {
        new WireOption("round_robin", "Round robin", "Distribute new connections evenly across healthy tunnels"),
        new WireOption("least_conn", "Lowest load", "Prefer the healthy tunnel with the fewest active connections"),
        new WireOption("latency", "Latency weighted", "Prefer the tunnel with the lowest measured keep-alive round-trip time"),
        new WireOption("failover", "Failover / priority", "Use the highest-priority healthy tunnel and fail over on demand"),
        new WireOption("adaptive", "Adaptive", "Blend latency, active load, recent failures and tunnel weight; the best overall tunnel is selected for each connection"),
    };

    public static readonly IReadOnlyList<WireOption> SshCiphers = new[]
    {
        new WireOption("auto", "Auto"),
        new WireOption("chacha20-poly1305", "ChaCha20-Poly1305"),
        new WireOption("aes128-gcm", "AES-128-GCM"),
        new WireOption("aes256-gcm", "AES-256-GCM"),
        new WireOption("aes128-ctr", "AES-128-CTR"),
        new WireOption("aes192-ctr", "AES-192-CTR"),
        new WireOption("aes256-ctr", "AES-256-CTR"),
    };

    public static readonly IReadOnlyList<WireOption> ThemeModes = new[]
    {
        new WireOption("system", "System"),
        new WireOption("light", "Light"),
        new WireOption("dark", "Dark"),
    };

    public static readonly IReadOnlyList<WireOption> TrafficModes = new[]
    {
        new WireOption("proxy", "System proxy", "Local HTTP/SOCKS5 endpoints with automatic Windows system proxy configuration. Applications that do not honour the Windows proxy are not routed through the tunnel."),
        new WireOption("tun", "TUN / VPN", "Routes all system IPv4 traffic through a Wintun adapter with tun2socks. DNS and UDP are carried by the UDP gateway; multdnstt runs as administrator by default."),
    };

    public static WireOption Strategy(string wire) => Strategies.FirstOrDefault(s => s.Wire == wire) ?? Strategies[0];
    public static WireOption ThemeMode(string wire) => ThemeModes.FirstOrDefault(s => s.Wire == wire) ?? ThemeModes[0];
    public static WireOption TrafficMode(string wire) => TrafficModes.FirstOrDefault(s => s.Wire == wire) ?? TrafficModes[0];
    public static string NormalizeCipher(string wire) => SshCiphers.Any(c => c.Wire == wire) ? wire : "auto";
}
