using MultDnstt.Models;

namespace MultDnstt.Services;

/// <summary>
/// Turns persisted UI state into the exact JSON document consumed by the Go
/// engine. Overrides are applied here so the Go side never needs to know about
/// profiles or the resolver list. Ported 1:1 from EngineConfigFactory.kt.
/// </summary>
public static class EngineConfigFactory
{
    public sealed class ResolvedClone
    {
        public required CloneSpec Spec { get; init; }
        public Profile? Profile { get; init; }
        public string Name { get; init; } = "tunnel";
        public string Domain { get; init; } = "";
        public string PublicKey { get; init; } = "";
        public string SshHost { get; init; } = "";
        public int SshPort { get; init; } = 22;
        public string SshUser { get; init; } = "root";
        public string SshPassword { get; init; } = "";
        public string SshPrivateKey { get; init; } = "";
        public string KeepAliveTarget { get; init; } = "";
        public List<ResolverEntry> Resolvers { get; init; } = new();

        public string? Problem
        {
            get
            {
                if (Profile == null) return "Parent profile was deleted";
                if (string.IsNullOrWhiteSpace(Domain)) return "Missing dnstt domain";
                if (string.IsNullOrWhiteSpace(PublicKey)) return "Missing dnstt public key";
                if (Resolvers.Count == 0) return "No enabled resolvers assigned";
                return null;
            }
        }
    }

    public static List<ResolvedClone> Resolve(AppState state)
    {
        var list = new List<ResolvedClone>(state.Clones.Count);
        foreach (var spec in state.Clones)
        {
            var profile = state.Profiles.FirstOrDefault(p => p.Id == spec.ProfileId);
            var o = spec.Overrides ?? new CloneOverrides();
            IEnumerable<string> resolverIds;
            if (spec.ResolverIds is { Count: > 0 }) resolverIds = spec.ResolverIds;
            else if (profile?.ResolverIds is { Count: > 0 }) resolverIds = profile.ResolverIds;
            else resolverIds = state.Resolvers.Where(r => r.Enabled).Select(r => r.Id);

            var resolvers = resolverIds
                .Distinct()
                .Select(id => state.Resolvers.FirstOrDefault(r => r.Id == id && r.Enabled))
                .Where(r => r != null)
                .Cast<ResolverEntry>()
                .ToList();

            list.Add(new ResolvedClone
            {
                Spec = spec,
                Profile = profile,
                Name = string.IsNullOrWhiteSpace(spec.Name) ? (string.IsNullOrWhiteSpace(profile?.Name) ? "tunnel" : profile!.Name) : spec.Name,
                Domain = (string.IsNullOrWhiteSpace(o.Domain) ? profile?.Domain ?? "" : o.Domain).Trim(),
                PublicKey = (string.IsNullOrWhiteSpace(o.PublicKey) ? profile?.PublicKey ?? "" : o.PublicKey).Trim(),
                SshHost = (string.IsNullOrWhiteSpace(o.SshHost) ? profile?.SshHost ?? "" : o.SshHost).Trim(),
                SshPort = o.SshPort > 0 ? o.SshPort : profile?.SshPort ?? 22,
                SshUser = Fallback(Fallback(o.SshUser, profile?.SshUser), "root"),
                SshPassword = Fallback(o.SshPassword, profile?.SshPassword),
                SshPrivateKey = Fallback(o.SshPrivateKey, profile?.SshPrivateKey),
                KeepAliveTarget = Fallback(o.KeepAliveTarget, profile?.KeepAliveTarget),
                Resolvers = resolvers,
            });
        }
        return list;
    }

    private static string Fallback(string? preferred, string? fallback) =>
        string.IsNullOrWhiteSpace(preferred) ? fallback ?? "" : preferred;

    public static EngineConfig BuildConfig(AppState state)
    {
        var resolved = Resolve(state);
        var s = state.Settings;
        var socksPort = Math.Clamp(s.SocksPort, 1024, 65534);
        var shareMode = s.HotshareEnabled && string.Equals(s.HotshareAuthMode, "userpass", StringComparison.OrdinalIgnoreCase) &&
                        (!string.IsNullOrWhiteSpace(s.HotshareUsername) || !string.IsNullOrWhiteSpace(s.HotsharePassword))
            ? "userpass" : "none";
        return new EngineConfig
        {
            Strategy = s.Strategy,
            SocksHost = "127.0.0.1",
            SocksPort = socksPort,
            UdpgwEnabled = s.UdpgwEnabled,
            UdpgwPort = Math.Clamp(s.UdpgwPort, 1024, 65535),
            UdpgwRemote = "127.0.0.1:7300",
            StickyUdp = s.StickyUdp,
            // Mapped DNS is an Android hev-socks5-tunnel feature; on Windows
            // host names are always resolved remotely by the SSH server.
            MappedDns = false,
            KeepAliveSeconds = Math.Clamp(s.KeepAliveSeconds, 10, 300),
            KeepAliveTarget = string.IsNullOrWhiteSpace(s.KeepAliveTarget) ? "1.1.1.1:443" : s.KeepAliveTarget,
            Utls = string.IsNullOrWhiteSpace(s.Utls) ? "default" : s.Utls,
            MaxConns = Math.Clamp(s.MaxConns, 16, 4096),
            ConnectTimeoutSec = Math.Clamp(s.ConnectTimeoutSec, 5, 300),
            AutoReconnect = s.AutoReconnect,
            LogLevel = s.LogLevel,
            SendBufferKb = Math.Clamp(s.SendBufferKb, 32, 8192),
            RecvBufferKb = Math.Clamp(s.RecvBufferKb, 32, 8192),
            Cipher = Options.NormalizeCipher(s.Cipher),
            Compression = s.Compression,
            TcpNoDelay = s.TcpNoDelay,
            MaxReconnect = Math.Clamp(s.MaxReconnect, 0, 1000),
            KcpNoDelay = s.KcpNoDelay,
            DnsPollIntervalMs = Math.Clamp(s.DnsPollIntervalMs, 100, 5000),
            DnsMaxPollIntervalMs = Math.Clamp(s.DnsMaxPollIntervalMs, 1000, 60000),
            ProbeOnConnect = s.ProbeOnConnect,
            Share = new EngineShareConfig
            {
                Enabled = s.HotshareEnabled,
                Bind = "0.0.0.0",
                SocksPort = socksPort,
                HttpPort = socksPort + 1,
                Auth = new EngineShareAuth
                {
                    Mode = shareMode,
                    Username = shareMode == "userpass" ? (s.HotshareUsername ?? "").Trim() : "",
                    Password = shareMode == "userpass" ? s.HotsharePassword : "",
                },
            },
            Clones = resolved.Select(r => new EngineClone
            {
                Id = r.Spec.Id,
                Name = r.Name,
                ProfileId = r.Spec.ProfileId,
                Enabled = r.Spec.Enabled,
                Priority = r.Spec.Priority,
                Weight = r.Spec.Weight,
                Domain = r.Domain,
                PublicKey = r.PublicKey.ToLowerInvariant().StartsWith("0x") ? r.PublicKey[2..].ToLowerInvariant() : r.PublicKey.ToLowerInvariant(),
                SshHost = r.SshHost,
                SshPort = r.SshPort,
                SshUser = r.SshUser,
                SshPassword = r.SshPassword,
                SshPrivateKey = r.SshPrivateKey,
                KeepAliveTarget = r.KeepAliveTarget,
                Resolvers = r.Resolvers.Select(res => new EngineResolver
                {
                    Id = res.Id,
                    Name = string.IsNullOrWhiteSpace(res.Name) ? res.Address : res.Name,
                    Address = res.Address,
                    Type = res.Type,
                }).ToList(),
            }).ToList(),
        };
    }

    /// <summary>Returns the engine config JSON, or an error message when no clones exist.</summary>
    public static (bool Ok, string? ConfigJson, string? Error) Build(AppState state, bool requireClones = true)
    {
        if (requireClones && state.Clones.Count == 0)
            return (false, null, "Create a profile and add at least one tunnel before connecting.");
        var config = BuildConfig(state);
        return (true, Json.Serialize(config), null);
    }

    public static List<string> ProblemSummary(AppState state) =>
        Resolve(state)
            .Where(r => r.Problem != null)
            .Select(r => $"{r.Name}: {r.Problem}")
            .ToList();
}
