using MultDnstt.Models;

namespace MultDnstt.Services;

/// <summary>
/// Bounded, in-memory log sink shared by the Go sidecar (drained on every
/// telemetry tick) and the UI. Never grows beyond 1500 lines.
/// </summary>
public sealed class LogStore
{
    public const int MaxLines = 1500;
    private readonly object _lock = new();
    private readonly LinkedList<LogLine> _buffer = new();

    public bool Paused { get; set; }
    public event Action? Changed;

    public void Append(IEnumerable<LogLine> entries)
    {
        if (Paused) return;
        var any = false;
        lock (_lock)
        {
            foreach (var entry in entries)
            {
                while (_buffer.Count >= MaxLines) _buffer.RemoveFirst();
                _buffer.AddLast(entry);
                any = true;
            }
        }
        if (any) Changed?.Invoke();
    }

    public void Local(string level, string scope, string message)
    {
        Append(new[]
        {
            new LogLine
            {
                T = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                Level = level,
                Scope = scope,
                Msg = message,
            },
        });
    }

    public void Clear()
    {
        lock (_lock) _buffer.Clear();
        Changed?.Invoke();
    }

    public List<LogLine> Snapshot()
    {
        lock (_lock) return _buffer.ToList();
    }

    public static int LevelRank(string level) => level.ToLowerInvariant() switch
    {
        "debug" => 0,
        "info" => 1,
        "warn" or "warning" => 2,
        "error" => 3,
        _ => 1,
    };

    private static bool Matches(LogLine line, string needle) =>
        string.IsNullOrEmpty(needle) ||
        line.Msg.Contains(needle, StringComparison.OrdinalIgnoreCase) ||
        line.Scope.Contains(needle, StringComparison.OrdinalIgnoreCase) ||
        line.Level.Contains(needle, StringComparison.OrdinalIgnoreCase);

    public List<LogLine> Filtered(string minLevel, string query = "", bool newestFirst = true)
    {
        var rank = LevelRank(minLevel);
        var needle = query.Trim();
        List<LogLine> items;
        lock (_lock)
        {
            items = _buffer.Where(l => LevelRank(l.Level) >= rank && Matches(l, needle)).ToList();
        }
        if (newestFirst) items.Reverse();
        return items;
    }

    public string ExportText(string minLevel = "debug", string query = "")
    {
        var rank = LevelRank(minLevel);
        var needle = query.Trim();
        List<LogLine> items;
        lock (_lock)
        {
            items = _buffer.Where(l => LevelRank(l.Level) >= rank && Matches(l, needle)).ToList();
        }
        return string.Join("\n", items.Select(l =>
            $"{Fmt.LogTime(l.T)} {l.Level.ToUpperInvariant()} [{l.Scope}] {l.Msg}"));
    }
}
