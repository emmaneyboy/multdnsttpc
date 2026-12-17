using System.Collections.Concurrent;
using System.Diagnostics;
using System.IO;
using System.Text;
using System.Text.Json;
using MultDnstt.Models;

namespace MultDnstt.Services;

public sealed class EngineRpcException : Exception
{
    public EngineRpcException(string message) : base(message) { }
}

/// <summary>
/// Owns the multdnstt-engine.exe sidecar process and speaks the newline
/// delimited JSON RPC defined by the Go sidecar. One request = one response
/// tagged by id; calls are safe to issue concurrently.
/// </summary>
public sealed class EngineProcess : IDisposable
{
    private Process? _process;
    private StreamWriter? _stdin;
    private readonly ConcurrentDictionary<long, TaskCompletionSource<JsonElement>> _pending = new();
    private readonly SemaphoreSlim _writeLock = new(1, 1);
    private readonly object _lifecycleLock = new();
    private long _nextId;
    private bool _disposing;
    private Task? _stdoutLoop;
    private Task? _stderrLoop;

    /// <summary>True once a "create" RPC succeeded and the engine has not been closed.</summary>
    public bool HasEngine { get; private set; }

    public event Action<string>? StderrLine;
    public event Action<string>? ProcessExited;

    private void EnsureProcess()
    {
        lock (_lifecycleLock)
        {
            if (_process != null && !_process.HasExited) return;
            if (_disposing) throw new EngineRpcException("engine process is shutting down");

            var exe = AppPaths.ResolveEngineExe();
            if (!File.Exists(exe))
                throw new EngineRpcException($"engine sidecar not found: {exe}");

            var psi = new ProcessStartInfo
            {
                FileName = exe,
                WorkingDirectory = Path.GetDirectoryName(exe)!,
                UseShellExecute = false,
                CreateNoWindow = true,
                RedirectStandardInput = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true,
                StandardOutputEncoding = new UTF8Encoding(false),
                StandardErrorEncoding = new UTF8Encoding(false),
            };
            var proc = new Process { StartInfo = psi, EnableRaisingEvents = true };
            proc.Exited += (_, _) => OnProcessExited(proc);
            if (!proc.Start()) throw new EngineRpcException("failed to start engine sidecar");
            _process = proc;
            _stdin = proc.StandardInput;
            _stdin.AutoFlush = false;
            _stdoutLoop = Task.Run(() => ReadStdoutLoopAsync(proc));
            _stderrLoop = Task.Run(() => ReadStderrLoopAsync(proc));
        }
    }

    private void OnProcessExited(Process proc)
    {
        lock (_lifecycleLock)
        {
            if (!ReferenceEquals(_process, proc)) return;
            _process = null;
            _stdin = null;
        }
        HasEngine = false;
        FailAllPending("engine sidecar exited unexpectedly");
        ProcessExited?.Invoke(proc.ExitCode.ToString());
    }

    private void FailAllPending(string reason)
    {
        foreach (var key in _pending.Keys.ToArray())
        {
            if (_pending.TryRemove(key, out var tcs)) tcs.TrySetException(new EngineRpcException(reason));
        }
    }

    private async Task ReadStdoutLoopAsync(Process proc)
    {
        try
        {
            while (true)
            {
                var line = await proc.StandardOutput.ReadLineAsync().ConfigureAwait(false);
                if (line == null) break;
                if (string.IsNullOrWhiteSpace(line)) continue;
                try
                {
                    using var doc = JsonDocument.Parse(line);
                    var root = doc.RootElement;
                    if (!root.TryGetProperty("id", out var idEl)) continue;
                    var id = idEl.GetInt64();
                    if (!_pending.TryRemove(id, out var tcs)) continue;
                    if (root.TryGetProperty("ok", out var okEl) && okEl.GetBoolean())
                    {
                        var result = root.TryGetProperty("result", out var resEl) ? resEl.Clone() : default;
                        tcs.TrySetResult(result);
                    }
                    else
                    {
                        var err = root.TryGetProperty("error", out var errEl) ? errEl.GetString() ?? "engine error" : "engine error";
                        tcs.TrySetException(new EngineRpcException(err));
                    }
                }
                catch (Exception ex)
                {
                    StderrLine?.Invoke("rpc parse error: " + ex.Message);
                }
            }
        }
        catch
        {
            // Process closed.
        }
    }

    private async Task ReadStderrLoopAsync(Process proc)
    {
        try
        {
            while (true)
            {
                var line = await proc.StandardError.ReadLineAsync().ConfigureAwait(false);
                if (line == null) break;
                StderrLine?.Invoke(line);
            }
        }
        catch
        {
            // Process closed.
        }
    }

    public async Task<JsonElement> InvokeAsync(string method, object? parameters = null, int timeoutMs = 20000)
    {
        EnsureProcess();
        var id = Interlocked.Increment(ref _nextId);
        var tcs = new TaskCompletionSource<JsonElement>(TaskCreationOptions.RunContinuationsAsynchronously);
        _pending[id] = tcs;
        try
        {
            var payload = JsonSerializer.Serialize(new
            {
                id,
                method,
                @params = parameters ?? new { },
            }, Json.Options);
            await _writeLock.WaitAsync().ConfigureAwait(false);
            try
            {
                var stdin = _stdin ?? throw new EngineRpcException("engine sidecar is not running");
                await stdin.WriteLineAsync(payload).ConfigureAwait(false);
                await stdin.FlushAsync().ConfigureAwait(false);
            }
            finally
            {
                _writeLock.Release();
            }
        }
        catch (Exception ex)
        {
            _pending.TryRemove(id, out _);
            throw new EngineRpcException("failed to send request to engine: " + ex.Message);
        }

        var completed = await Task.WhenAny(tcs.Task, Task.Delay(timeoutMs)).ConfigureAwait(false);
        if (completed != tcs.Task)
        {
            _pending.TryRemove(id, out _);
            throw new EngineRpcException($"engine request '{method}' timed out after {timeoutMs} ms");
        }
        return await tcs.Task.ConfigureAwait(false);
    }

    // ------------------------------------------------------------------
    // Typed helpers
    // ------------------------------------------------------------------

    public async Task<string> VersionAsync()
    {
        var r = await InvokeAsync("version").ConfigureAwait(false);
        return r.TryGetProperty("version", out var v) ? v.GetString() ?? "" : "";
    }

    public async Task CreateAsync(string configJson)
    {
        await InvokeAsync("create", new { configJson }, 30000).ConfigureAwait(false);
        HasEngine = true;
    }

    public async Task<JsonElement> StartEngineAsync()
    {
        var result = await InvokeAsync("start", null, 30000).ConfigureAwait(false);
        HasEngine = true;
        return result;
    }

    public async Task StopEngineAsync()
    {
        if (!HasEngine) return;
        await InvokeAsync("stop", null, 30000).ConfigureAwait(false);
    }

    public async Task CloseEngineAsync()
    {
        if (!HasEngine) return;
        try
        {
            await InvokeAsync("close", null, 20000).ConfigureAwait(false);
        }
        finally
        {
            HasEngine = false;
        }
    }

    public async Task<ReconcileReport> UpdateConfigAsync(string configJson)
    {
        var r = await InvokeAsync("updateConfig", new { configJson }, 30000).ConfigureAwait(false);
        return r.Deserialize<ReconcileReport>(Json.Options) ?? new ReconcileReport();
    }

    public async Task<EngineSnapshot> SnapshotAsync()
    {
        var r = await InvokeAsync("snapshot", null, 8000).ConfigureAwait(false);
        return r.Deserialize<EngineSnapshot>(Json.Options) ?? new EngineSnapshot();
    }

    public Task ResetStatsAsync() => InvokeAsync("resetStats", null, 8000);

    public async Task<List<LogLine>> DrainLogsAsync()
    {
        var r = await InvokeAsync("drainLogs", null, 8000).ConfigureAwait(false);
        return r.Deserialize<List<LogLine>>(Json.Options) ?? new List<LogLine>();
    }

    public async Task<PingReport> PingAsync(PingRequest request)
    {
        var r = await InvokeAsync("ping", new { request }, 45000).ConfigureAwait(false);
        return r.Deserialize<PingReport>(Json.Options) ?? new PingReport { Message = "empty ping response" };
    }

    public Task NotifyNetworkChangeAsync() => InvokeAsync("notifyNetworkChange", null, 8000);

    public Task RecoverCloneAsync(string cloneId) =>
        InvokeAsync("recoverClone", new { cloneId }, 8000);

    public Task SetBindInterfaceAsync(int ifIndex) =>
        InvokeAsync("setBindInterface", new { ifIndex }, 8000);

    public async Task<TunStatus> TunStartAsync(object tunRequest)
    {
        var r = await InvokeAsync("tunStart", tunRequest, 40000).ConfigureAwait(false);
        return r.Deserialize<TunStatus>(Json.Options) ?? new TunStatus();
    }

    public async Task<TunStatus> TunStopAsync()
    {
        var r = await InvokeAsync("tunStop", null, 20000).ConfigureAwait(false);
        return r.Deserialize<TunStatus>(Json.Options) ?? new TunStatus();
    }

    public async Task<TunStatus> TunStatusAsync()
    {
        var r = await InvokeAsync("tunStatus", null, 8000).ConfigureAwait(false);
        return r.Deserialize<TunStatus>(Json.Options) ?? new TunStatus();
    }

    public async Task ShutdownAsync()
    {
        if (_process == null) return;
        try
        {
            using var cts = new CancellationTokenSource(3000);
            var t = InvokeAsync("shutdown", null, 3000);
            await Task.WhenAny(t, Task.Delay(1500)).ConfigureAwait(false);
        }
        catch
        {
            // ignore
        }
        try
        {
            var proc = _process;
            if (proc != null && !proc.HasExited)
            {
                if (!proc.WaitForExit(1500)) proc.Kill(entireProcessTree: true);
            }
        }
        catch
        {
            // ignore
        }
    }

    public void Dispose()
    {
        if (_disposing) return;
        _disposing = true;
        try
        {
            ShutdownAsync().GetAwaiter().GetResult();
        }
        catch
        {
            // ignore
        }
        try { _process?.Dispose(); } catch { /* ignore */ }
        _process = null;
        HasEngine = false;
    }
}
