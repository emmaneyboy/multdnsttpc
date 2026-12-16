using MultDnstt.Models;

namespace MultDnstt.Services;

/// <summary>
/// Throttled telemetry pump (800 ms while the engine exists, slower when idle),
/// mirroring Android's TelemetryManager: polls the engine snapshot, drains Go
/// logs into the LogStore and publishes combined telemetry for the UI.
/// </summary>
public sealed class TelemetryService : IDisposable
{
    private readonly EngineProcess _engine;
    private readonly LogStore _logs;
    private readonly CancellationTokenSource _cts = new();
    private Task? _loop;

    public Telemetry Current { get; private set; } = new();
    public event Action<Telemetry>? Updated;

    public TelemetryService(EngineProcess engine, LogStore logs)
    {
        _engine = engine;
        _logs = logs;
    }

    public void Start()
    {
        _loop ??= Task.Run(() => LoopAsync(_cts.Token));
    }

    private async Task LoopAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            var interval = 1500;
            try
            {
                if (_engine.HasEngine)
                {
                    var snapshot = await _engine.SnapshotAsync().ConfigureAwait(false);
                    try
                    {
                        var newLogs = await _engine.DrainLogsAsync().ConfigureAwait(false);
                        if (newLogs.Count > 0) _logs.Append(newLogs);
                    }
                    catch
                    {
                        // Log drain must never stop telemetry.
                    }
                    Current = new Telemetry
                    {
                        Engine = snapshot,
                        // The engine counters cover every proxied byte; in TUN
                        // mode all system traffic traverses the same SOCKS
                        // balancer, so they double as the tunnel counters.
                        TunTxBytes = snapshot.TotalTxBytes,
                        TunRxBytes = snapshot.TotalRxBytes,
                        TunTxBps = snapshot.TxBps,
                        TunRxBps = snapshot.RxBps,
                        TunRunning = snapshot.Running,
                        UpdatedAt = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                    };
                    interval = 800;
                }
                else
                {
                    if (Current.Engine.Running || Current.Engine.Clones.Count > 0 || Current.UpdatedAt == 0)
                    {
                        Current = new Telemetry();
                    }
                }
                Updated?.Invoke(Current);
            }
            catch
            {
                // Sidecar restarting / closing: keep polling.
            }
            try
            {
                await Task.Delay(interval, ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException)
            {
                break;
            }
        }
    }

    public void Dispose()
    {
        try { _cts.Cancel(); } catch { /* ignore */ }
        try { _loop?.Wait(500); } catch { /* ignore */ }
        _cts.Dispose();
    }
}
