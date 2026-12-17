namespace MultDnstt.Models;

// JSON DTOs mirroring the Go core wire format. Property names map 1:1 through
// the camelCase serializer policy used everywhere in the app.

public sealed class EngineResolver
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string Address { get; set; } = "";
    public string Type { get; set; } = "";
}

public sealed class EngineClone
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string ProfileId { get; set; } = "";
    public bool Enabled { get; set; } = true;
    public int Priority { get; set; } = 10;
    public int Weight { get; set; } = 1;
    public string Domain { get; set; } = "";
    public string PublicKey { get; set; } = "";
    public string SshHost { get; set; } = "";
    public int SshPort { get; set; } = 22;
    public string SshUser { get; set; } = "root";
    public string SshPassword { get; set; } = "";
    public string SshPrivateKey { get; set; } = "";
    public List<EngineResolver> Resolvers { get; set; } = new();
    public string KeepAliveTarget { get; set; } = "";
}

public sealed class EngineShareAuth
{
    public string Mode { get; set; } = "none";
    public string Username { get; set; } = "";
    public string Password { get; set; } = "";
}

public sealed class EngineShareConfig
{
    public bool Enabled { get; set; }
    public string Bind { get; set; } = "0.0.0.0";
    public int SocksPort { get; set; } = 10808;
    public int HttpPort { get; set; } = 10809;
    public EngineShareAuth Auth { get; set; } = new();
}

public sealed class EngineConfig
{
    public string Strategy { get; set; } = "adaptive";
    public string SocksHost { get; set; } = "127.0.0.1";
    public int SocksPort { get; set; } = 10808;
    public bool UdpgwEnabled { get; set; } = true;
    public int UdpgwPort { get; set; } = 7300;
    public string UdpgwRemote { get; set; } = "127.0.0.1:7300";
    public bool StickyUdp { get; set; } = true;
    public bool MappedDns { get; set; } = false;
    public int KeepAliveSeconds { get; set; } = 10;
    public string KeepAliveTarget { get; set; } = "1.1.1.1:443";
    public string Utls { get; set; } = "default";
    public int MaxConns { get; set; } = 512;
    public int ConnectTimeoutSec { get; set; } = 20;
    public bool AutoReconnect { get; set; } = true;
    public string LogLevel { get; set; } = "info";
    public int SendBufferKb { get; set; } = 1024;
    public int RecvBufferKb { get; set; } = 4096;
    public string Cipher { get; set; } = "auto";
    public bool Compression { get; set; } = false;
    public bool TcpNoDelay { get; set; } = true;
    public int MaxReconnect { get; set; } = 5;
    public bool KcpNoDelay { get; set; } = false;
    public int DnsPollIntervalMs { get; set; } = 500;
    public int DnsMaxPollIntervalMs { get; set; } = 10000;
    public bool ProbeOnConnect { get; set; } = true;
    public EngineShareConfig Share { get; set; } = new();
    public List<EngineClone> Clones { get; set; } = new();
}

public sealed class CloneSnapshot
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string ProfileId { get; set; } = "";
    public string Domain { get; set; } = "";
    public string State { get; set; } = "stopped";
    public bool Enabled { get; set; }
    public int Priority { get; set; }
    public int Weight { get; set; } = 1;
    public string Resolver { get; set; } = "";
    public string ResolverKey { get; set; } = "";
    public long LatencyMs { get; set; }
    public long TxBytes { get; set; }
    public long RxBytes { get; set; }
    public double TxBps { get; set; }
    public double RxBps { get; set; }
    public long ActiveConns { get; set; }
    public long TotalConns { get; set; }
    public int Failures { get; set; }
    public int SoftFailures { get; set; }
    public long Score { get; set; }
    public long ResolverScore { get; set; }
    public string LastError { get; set; } = "";
    public long UptimeMs { get; set; }

    public long TotalBytes => TxBytes + RxBytes;
}

public sealed class ResolverSnapshot
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string Address { get; set; } = "";
    public string Type { get; set; } = "";
    public string Key { get; set; } = "";
    public long Score { get; set; }
    public long RttMs { get; set; }
    public bool Healthy { get; set; }
    public double SuccessRate { get; set; }
    public long Successes { get; set; }
    public long Failures { get; set; }
    public long Timeouts { get; set; }
    public int SoftFailures { get; set; }
    public int ConsecutiveFailures { get; set; }
    public int InUse { get; set; }
    public string LastError { get; set; } = "";
    public long LastCheckedMs { get; set; }
    public long LastOkMs { get; set; }
}

public sealed class ShareSnapshot
{
    public bool Enabled { get; set; }
    public bool Active { get; set; }
    public string Bind { get; set; } = "";
    public string SocksAddr { get; set; } = "";
    public int SocksPort { get; set; }
    public string HttpAddr { get; set; } = "";
    public int HttpPort { get; set; }
    public bool HttpRunning { get; set; }
    public string AuthMode { get; set; } = "none";
    public bool HasAuth { get; set; }
}

public sealed class UdpGwSnapshot
{
    public bool Enabled { get; set; }
    public string Health { get; set; } = "";
    public string PinnedCloneId { get; set; } = "";
    public string PinnedCloneName { get; set; } = "";
    public string PinnedCloneState { get; set; } = "";
    public long Datagrams { get; set; }
    public long Failovers { get; set; }
    public int ActiveSessions { get; set; }
    public string LocalAddr { get; set; } = "";
    public string LastError { get; set; } = "";
    public long PinnedSinceMs { get; set; }
}

public sealed class EngineSnapshot
{
    public bool Running { get; set; }
    public string Version { get; set; } = "";
    public long StartedAtMs { get; set; }
    public string Strategy { get; set; } = "";
    public string SocksAddr { get; set; } = "";
    public ShareSnapshot Share { get; set; } = new();
    public int Healthy { get; set; }
    public int Active { get; set; }
    public int Total { get; set; }
    public long TotalTxBytes { get; set; }
    public long TotalRxBytes { get; set; }
    public double TxBps { get; set; }
    public double RxBps { get; set; }
    public long ActiveConns { get; set; }
    public long TotalConns { get; set; }
    public UdpGwSnapshot Udpgw { get; set; } = new();
    public List<CloneSnapshot> Clones { get; set; } = new();
    public List<ResolverSnapshot> Resolvers { get; set; } = new();

    public long TotalBytes => TotalTxBytes + TotalRxBytes;
}

public sealed class ReconcileReport
{
    public bool Running { get; set; }
    public int Started { get; set; }
    public int Restarted { get; set; }
    public int Kept { get; set; }
    public int Removed { get; set; }
    public bool SocksRebound { get; set; }
    public bool HttpProxyRebounded { get; set; }
    public string Message { get; set; } = "";
}

public sealed class LogLine
{
    public long T { get; set; }
    public string Level { get; set; } = "info";
    public string Scope { get; set; } = "app";
    public string Msg { get; set; } = "";
}

public sealed class PingRequest
{
    public string CloneId { get; set; } = "";
    public string Target { get; set; } = "";
    public int TimeoutMs { get; set; } = 8000;
    public bool IncludeResolvers { get; set; } = true;
}

public sealed class PingTarget
{
    public bool Ok { get; set; }
    public long RttMs { get; set; }
    public string Error { get; set; } = "";
}

public sealed class PingClone
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string State { get; set; } = "";
    public bool Ok { get; set; }
    public long RttMs { get; set; }
    public string Error { get; set; } = "";
    public string Target { get; set; } = "";
    public long UptimeMs { get; set; }
    public string Resolver { get; set; } = "";
    public int Failures { get; set; }
    public int SoftFailures { get; set; }
    public long Score { get; set; }
    public long ResolverScore { get; set; }
    public string LastError { get; set; } = "";
}

public sealed class PingResolver
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string Address { get; set; } = "";
    public string Type { get; set; } = "";
    public bool Ok { get; set; }
    public long RttMs { get; set; }
    public string Error { get; set; } = "";
    public long Score { get; set; }
    public double SuccessRate { get; set; }
    public long Timeouts { get; set; }
    public int ConsecutiveFailures { get; set; }
    public int InUse { get; set; }
    public bool Healthy { get; set; }
    public string LastError { get; set; } = "";
}

public sealed class PingReport
{
    public string Target { get; set; } = "";
    public PingTarget Overall { get; set; } = new();
    public List<PingClone> Clones { get; set; } = new();
    public List<PingResolver> Resolvers { get; set; } = new();
    public long StartedAt { get; set; }
    public long DurationMs { get; set; }
    public string Message { get; set; } = "";
}

/// <summary>Combined UI telemetry: engine counters plus TUN-mode aliases.</summary>
public sealed class Telemetry
{
    public EngineSnapshot Engine { get; set; } = new();
    public long TunTxBytes { get; set; }
    public long TunRxBytes { get; set; }
    public double TunTxBps { get; set; }
    public double TunRxBps { get; set; }
    public long TunPacketsTx { get; set; }
    public long TunPacketsRx { get; set; }
    public bool TunRunning { get; set; }
    public long UpdatedAt { get; set; }

    public long TunTotalBytes => TunTxBytes + TunRxBytes;
    public double TunTotalBps => TunTxBps + TunRxBps;
}

public sealed class TunStatus
{
    public bool Running { get; set; }
    public string Name { get; set; } = "";
    public string Error { get; set; } = "";
}

public sealed class PingReportEnvelope
{
    public PingReport? Report { get; set; }
}
