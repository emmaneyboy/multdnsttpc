using System.ComponentModel;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Windows.Threading;
using MultDnstt.Models;
using MultDnstt.Services;

namespace MultDnstt.ViewModels;

/// <summary>
/// PC equivalent of Android's MainViewModel + LogRepository + TelemetryManager
/// bindings: holds the persisted AppState, orchestrates engine reconcile,
/// connection toggling, diagnostics, logs and navigation. Views bind directly
/// to this object (and to SettingsViewModel for the settings draft).
/// </summary>
public sealed class MainViewModel : INotifyPropertyChanged, IDisposable
{
    private readonly AppRepository _repo;
    private readonly EngineProcess _engine;
    private readonly ConnectionManager _conn;
    private readonly TelemetryService _telemetry;
    private readonly LogStore _logs;
    private readonly SystemProxyService _proxy;
    private readonly Dispatcher _dispatcher;
    private readonly SemaphoreSlim _reconcileLock = new(1, 1);

    private Telemetry _telemetryData = new();
    private PingReport? _pingReport;
    private bool _pinging;
    private string _currentPage = "dashboard";
    private string _logLevelFilter = "debug";
    private string _logQuery = "";
    private string _diagnosticsTarget;
    private readonly HashSet<string> _revealedProfiles = new();
    private bool _toggling;
    private bool _disposed;

    public AppRepository Repository => _repo;
    public EngineProcess Engine => _engine;
    public ConnectionManager Connection => _conn;
    public LogStore Logs => _logs;
    public SystemProxyService Proxy => _proxy;
    public SettingsViewModel SettingsVm { get; }

    public event PropertyChangedEventHandler? PropertyChanged;
    public event Action<string>? MessageShown;
    public event Action? StateChanged;

    public MainViewModel(AppRepository repo, EngineProcess engine, ConnectionManager conn, TelemetryService telemetry, LogStore logs, SystemProxyService proxy)
    {
        _repo = repo;
        _engine = engine;
        _conn = conn;
        _telemetry = telemetry;
        _logs = logs;
        _proxy = proxy;
        _dispatcher = Dispatcher.CurrentDispatcher;
        _diagnosticsTarget = repo.State.Settings.KeepAliveTarget;
        SettingsVm = new SettingsViewModel(this);

        _telemetry.Updated += OnTelemetryUpdated;
        _logs.Changed += OnLogsChanged;
        _conn.StateChanged += OnConnectionStateChanged;
        _repo.State.Settings.ThemeMode ??= "system";
    }

    // ------------------------------------------------------------------
    // Infrastructure
    // ------------------------------------------------------------------

    private void RaiseAll()
    {
        PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(string.Empty));
    }

    private void OnTelemetryUpdated(Telemetry telemetry)
    {
        if (_disposed) return;
        _dispatcher.BeginInvoke(() =>
        {
            _telemetryData = telemetry;
            RaiseAll();
        });
    }

    private void OnLogsChanged()
    {
        if (_disposed) return;
        _dispatcher.BeginInvoke(() =>
        {
            _logRowsCache = null;
            RaiseAll();
        });
    }

    private void OnConnectionStateChanged(VpnState state)
    {
        if (_disposed) return;
        _dispatcher.BeginInvoke(() =>
        {
            RaiseAll();
            if (state.Phase == VpnPhase.Error && !string.IsNullOrEmpty(state.Message))
                MessageShown?.Invoke(state.Message);
            if (state.Phase == VpnPhase.Connected)
            {
                // Pull one snapshot immediately so the dashboard updates without waiting a tick.
                _ = RefreshTelemetryNowAsync();
            }
        });
    }

    private async Task RefreshTelemetryNowAsync()
    {
        try
        {
            if (!_engine.HasEngine) return;
            var snap = await _engine.SnapshotAsync();
            var newLogs = await _engine.DrainLogsAsync();
            if (newLogs.Count > 0) _logs.Append(newLogs);
            _telemetryData = new Telemetry
            {
                Engine = snap,
                TunTxBytes = snap.TotalTxBytes,
                TunRxBytes = snap.TotalRxBytes,
                TunTxBps = snap.TxBps,
                TunRxBps = snap.RxBps,
                TunRunning = snap.Running,
                UpdatedAt = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
            };
            RaiseAll();
        }
        catch
        {
            // Telemetry will catch up on the next tick.
        }
    }

    public void ShowMessage(string text) => MessageShown?.Invoke(text);

    // ------------------------------------------------------------------
    // Navigation
    // ------------------------------------------------------------------

    private readonly Stack<string> _navHistory = new();
    public string CurrentPage
    {
        get => _currentPage;
        set => Navigate(value);
    }
    public string PageTitle => _currentPage switch
    {
        "dashboard" => "Overview",
        "tunnels" => "Tunnels",
        "profiles" => "Profiles",
        "resolvers" => "Resolvers",
        "more" => "More",
        "diagnostics" => "Diagnostics",
        "settings" => "Settings",
        "logs" => "Live logs",
        _ => "Overview",
    };
    public bool IsTopLevelPage => _currentPage is "dashboard" or "tunnels" or "profiles" or "resolvers" or "more";
    public bool ShowLogsAction => _currentPage is "dashboard" or "more";

    public void Navigate(string page)
    {
        if (string.IsNullOrEmpty(page) || _currentPage == page) return;
        _navHistory.Push(_currentPage);
        NavigateInternal(page);
    }

    public void GoBack()
    {
        if (_navHistory.Count == 0)
        {
            NavigateInternal("dashboard");
            return;
        }
        var previous = _navHistory.Pop();
        if (previous is "settings" or "diagnostics" or "logs") previous = "more";
        NavigateInternal(previous == _currentPage ? "dashboard" : previous);
    }

    private void NavigateInternal(string page)
    {
        if (page == "settings") SettingsVm.SyncFromState();
        _currentPage = page;
        RaiseAll();
    }

    // ------------------------------------------------------------------
    // Core state + persistence + live reconcile
    // ------------------------------------------------------------------

    public AppState State => _repo.State;
    public AppSettings Settings => _repo.State.Settings;
    public Telemetry Telemetry => _telemetryData;
    public VpnState Vpn => _conn.State;
    public PingReport? PingReport => _pingReport;
    public bool Pinging => _pinging;
    public bool IsElevated => _conn.IsElevated;

    private async Task PersistAsync(Action<AppState> transform)
    {
        await _repo.MutateAsync(transform);
        StateChanged?.Invoke();
        RaiseAll();
        await ReconcileNowAsync();
    }

    private async Task ReconcileNowAsync()
    {
        if (!_engine.HasEngine) return;
        await _reconcileLock.WaitAsync();
        try
        {
            var (ok, config, error) = EngineConfigFactory.Build(_repo.State, requireClones: false);
            if (!ok || config == null)
            {
                _logs.Local("warn", "engine", $"reconcile skipped: {error}");
                return;
            }
            try
            {
                var report = await _conn.UpdateConfigAsync(config);
                if (report != null) _logs.Local("info", "engine", $"reconcile: {report.Message}");
            }
            catch (Exception ex)
            {
                _logs.Local("error", "engine", "reconcile failed: " + ex.Message);
            }
        }
        finally
        {
            _reconcileLock.Release();
        }
    }

    // ------------------------------------------------------------------
    // Connection
    // ------------------------------------------------------------------

    public async Task ToggleVpnAsync()
    {
        if (_toggling) return;
        _toggling = true;
        RaiseAll();
        try
        {
            if (_conn.State.IsActive)
            {
                await _conn.StopAsync();
                return;
            }
            var launch = _conn.PrepareLaunch(_repo.State, ShowMessage);
            if (launch == null) return;
            if (launch.Mode == "tun" && !_conn.IsElevated)
            {
                _conn.SetError("TUN mode requires administrator rights. Restart multdnstt as administrator.");
                return;
            }
            await _conn.StartAsync(launch);
        }
        finally
        {
            _toggling = false;
            RaiseAll();
        }
    }

    public async Task ReconnectAsync()
    {
        if (_toggling) return;
        _toggling = true;
        RaiseAll();
        try
        {
            await _conn.ReconnectAsync();
        }
        finally
        {
            _toggling = false;
            RaiseAll();
        }
    }

    public async Task ResetTrafficStatsAsync()
    {
        await _conn.ResetStatsAsync();
        _logs.Local("info", "engine", "traffic counters reset");
        ShowMessage("Traffic counters reset");
        await RefreshTelemetryNowAsync();
    }

    // ------------------------------------------------------------------
    // Profiles
    // ------------------------------------------------------------------

    public async Task SaveProfileAsync(Profile profile)
    {
        await PersistAsync(s =>
        {
            var idx = s.Profiles.FindIndex(p => p.Id == profile.Id);
            if (idx >= 0) s.Profiles[idx] = profile;
            else s.Profiles.Add(profile);
            s.ActiveProfileId ??= profile.Id;
        });
    }

    public async Task DeleteProfileAsync(string id)
    {
        await PersistAsync(s =>
        {
            s.Profiles.RemoveAll(p => p.Id == id);
            s.Clones.RemoveAll(c => c.ProfileId == id);
            if (s.ActiveProfileId == id) s.ActiveProfileId = s.Profiles.FirstOrDefault()?.Id;
        });
        _revealedProfiles.Remove(id);
    }

    public async Task DuplicateProfileAsync(string id)
    {
        await PersistAsync(s =>
        {
            var original = s.Profiles.FirstOrDefault(p => p.Id == id);
            if (original == null) return;
            var copy = original.Clone();
            copy.Id = Ids.NewId();
            copy.Name = UniqueName(original.Name, n => s.Profiles.Any(p => string.Equals(p.Name, n, StringComparison.OrdinalIgnoreCase)));
            s.Profiles.Add(copy);
        });
    }

    // ------------------------------------------------------------------
    // Standard naming: <name>-<10 hex chars> instead of "#1", "copy 2", "(2)"
    // ------------------------------------------------------------------

    private static readonly Regex SessionSuffix = new("-[0-9a-f]{10}$", RegexOptions.Compiled);

    public static string RandomSuffix(int length = 10)
    {
        var bytes = RandomNumberGenerator.GetBytes((length + 1) / 2);
        return Convert.ToHexString(bytes).ToLowerInvariant()[..length];
    }

    public static string Slug(string? name, string fallback = "tunnel")
    {
        var text = (name ?? "").Trim().ToLowerInvariant();
        var sb = new StringBuilder(text.Length);
        var lastDash = false;
        foreach (var ch in text)
        {
            if (char.IsLetterOrDigit(ch) && ch < 128)
            {
                sb.Append(ch);
                lastDash = false;
            }
            else if (!lastDash && sb.Length > 0)
            {
                sb.Append('-');
                lastDash = true;
            }
        }
        var slug = sb.ToString().Trim('-');
        if (slug.Length > 28) slug = slug[..28].Trim('-');
        return slug.Length == 0 ? fallback : slug;
    }

    /// <summary>Strips a trailing -&lt;10 hex&gt; suffix so duplicates do not stack suffixes.</summary>
    public static string BaseSessionName(string? name)
    {
        var trimmed = (name ?? "").Trim();
        var stripped = SessionSuffix.Replace(trimmed, "");
        return string.IsNullOrWhiteSpace(stripped) ? trimmed : stripped;
    }

    /// <summary>Generates a standard session name such as "amsterdam-a-3f9c2b1a7d".</summary>
    public static string SessionName(string? baseName)
    {
        var slug = Slug(BaseSessionName(baseName), "tunnel");
        return $"{slug}-{RandomSuffix()}";
    }

    private static string UniqueName(string baseName, Func<string, bool> exists)
    {
        if (!string.IsNullOrWhiteSpace(baseName) && !exists(baseName)) return baseName;
        for (var i = 0; i < 8; i++)
        {
            var candidate = $"{baseName}-{RandomSuffix()}";
            if (!exists(candidate)) return candidate;
        }
        return $"{baseName}-{RandomSuffix(16)}";
    }

    public async Task SetActiveProfileAsync(string id)
    {
        await PersistAsync(s => s.ActiveProfileId = id);
    }

    public void ToggleProfileReveal(string id)
    {
        if (!_revealedProfiles.Remove(id)) _revealedProfiles.Add(id);
        RaiseAll();
    }

    public bool IsProfileRevealed(string id) => _revealedProfiles.Contains(id);

    // ------------------------------------------------------------------
    // Tunnels (stored as "clones" in the shared state schema)
    // ------------------------------------------------------------------

    private static List<string> ResolverPool(AppState state, Profile? profile)
    {
        var enabled = state.Resolvers.Where(r => r.Enabled).Select(r => r.Id).ToHashSet();
        var fromProfile = profile?.ResolverIds?.Where(id => enabled.Contains(id)).Distinct().ToList() ?? new List<string>();
        return fromProfile.Count > 0 ? fromProfile : enabled.ToList();
    }

    private static List<string> PreferredResolverOrder(List<string> pool, string preferred) =>
        new[] { preferred }.Concat(pool.Where(id => id != preferred)).ToList();

    private static List<List<string>> DistributedResolverPicks(List<string> pool, int count)
    {
        if (pool.Count == 0) return Enumerable.Range(0, count).Select(_ => new List<string>()).ToList();
        var shuffled = pool.OrderBy(_ => Random.Shared.Next()).ToList();
        return Enumerable.Range(0, count)
            .Select(index => PreferredResolverOrder(pool, shuffled[index % shuffled.Count]))
            .ToList();
    }

    public async Task AddClonesAsync(string profileId, int count)
    {
        if (count <= 0) return;
        await PersistAsync(s =>
        {
            var profile = s.Profiles.FirstOrDefault(p => p.Id == profileId);
            if (profile == null) return;
            var picks = DistributedResolverPicks(ResolverPool(s, profile), count);
            var usedNames = s.Clones.Select(c => c.Name).ToHashSet(StringComparer.OrdinalIgnoreCase);
            for (var i = 0; i < count; i++)
            {
                var name = NewTunnelName(profile.Name, usedNames);
                usedNames.Add(name);
                s.Clones.Add(new CloneSpec
                {
                    Id = Ids.NewId(),
                    Name = name,
                    ProfileId = profileId,
                    ResolverIds = picks[i],
                });
            }
            s.ActiveProfileId ??= profileId;
        });
    }

    private static string NewTunnelName(string? profileName, HashSet<string> usedNames)
    {
        for (var i = 0; i < 8; i++)
        {
            var candidate = SessionName(profileName);
            if (!usedNames.Contains(candidate)) return candidate;
        }
        return $"{Slug(BaseSessionName(profileName), "tunnel")}-{RandomSuffix(16)}";
    }

    public async Task AddClonesFromActiveAsync(int count)
    {
        var state = _repo.State;
        var active = state.ActiveProfileId ?? state.Profiles.FirstOrDefault()?.Id;
        if (active == null)
        {
            ShowMessage("Create a profile first");
            return;
        }
        await AddClonesAsync(active, count);
    }

    public async Task UpdateCloneAsync(CloneSpec spec)
    {
        await PersistAsync(s =>
        {
            var idx = s.Clones.FindIndex(c => c.Id == spec.Id);
            if (idx >= 0) s.Clones[idx] = spec;
        });
    }

    public async Task DeleteCloneAsync(string id)
    {
        await PersistAsync(s => s.Clones.RemoveAll(c => c.Id == id));
    }

    public async Task DeleteClonesForProfileAsync(string? profileId)
    {
        await PersistAsync(s =>
        {
            if (profileId == null) s.Clones.Clear();
            else s.Clones.RemoveAll(c => c.ProfileId == profileId);
        });
    }

    public async Task DuplicateCloneAsync(string id)
    {
        await PersistAsync(s =>
        {
            var original = s.Clones.FirstOrDefault(c => c.Id == id);
            if (original == null) return;
            var used = s.Clones.Select(c => c.Name).ToHashSet(StringComparer.OrdinalIgnoreCase);
            var copy = original.Clone();
            copy.Id = Ids.NewId();
            copy.Name = NewTunnelName(BaseSessionName(original.Name), used);
            s.Clones.Add(copy);
        });
    }

    public async Task ReshuffleCloneResolverAsync(string id)
    {
        var snapshot = _repo.State;
        var clone = snapshot.Clones.FirstOrDefault(c => c.Id == id);
        if (clone == null) return;
        var profile = snapshot.Profiles.FirstOrDefault(p => p.Id == clone.ProfileId);
        var pool = ResolverPool(snapshot, profile);
        if (pool.Count == 0)
        {
            ShowMessage("No enabled resolvers to assign");
            return;
        }
        var currentPreferred = clone.ResolverIds.FirstOrDefault();
        var alternatives = pool.Where(r => r != currentPreferred).ToList();
        var choices = alternatives.Count > 0 ? alternatives : pool;
        var pick = choices[Random.Shared.Next(choices.Count)];
        var resolverIds = PreferredResolverOrder(pool, pick);
        var pickName = snapshot.Resolvers.FirstOrDefault(r => r.Id == pick) is { } resolver
            ? (string.IsNullOrWhiteSpace(resolver.Name) ? resolver.Address : resolver.Name)
            : pick;
        await PersistAsync(s =>
        {
            var target = s.Clones.FirstOrDefault(c => c.Id == id);
            if (target != null) target.ResolverIds = resolverIds;
        });
        ShowMessage($"Resolver for \u201c{clone.Name}\u201d set to {pickName}");
    }

    public async Task SetCloneEnabledAsync(string id, bool enabled)
    {
        await PersistAsync(s =>
        {
            var target = s.Clones.FirstOrDefault(c => c.Id == id);
            if (target != null) target.Enabled = enabled;
        });
    }

    // ------------------------------------------------------------------
    // Resolvers
    // ------------------------------------------------------------------

    public async Task SaveResolverAsync(ResolverEntry entry)
    {
        await PersistAsync(s =>
        {
            var idx = s.Resolvers.FindIndex(r => r.Id == entry.Id);
            if (idx >= 0) s.Resolvers[idx] = entry;
            else s.Resolvers.Add(entry);
        });
    }

    public async Task DeleteResolverAsync(string id)
    {
        await PersistAsync(s =>
        {
            s.Resolvers.RemoveAll(r => r.Id == id);
            foreach (var p in s.Profiles) p.ResolverIds.Remove(id);
            foreach (var c in s.Clones) c.ResolverIds.Remove(id);
        });
    }

    public async Task SetResolverEnabledAsync(string id, bool enabled)
    {
        await PersistAsync(s =>
        {
            var target = s.Resolvers.FirstOrDefault(r => r.Id == id);
            if (target != null) target.Enabled = enabled;
        });
    }

    public async Task AddPresetsAsync(IEnumerable<ResolverEntry> entries)
    {
        await PersistAsync(s =>
        {
            var existing = s.Resolvers.Select(r => r.Type + "|" + r.Address).ToHashSet();
            foreach (var entry in entries)
            {
                if (existing.Contains(entry.Type + "|" + entry.Address)) continue;
                var copy = entry.Clone();
                copy.Id = Ids.NewId();
                copy.Preset = true;
                s.Resolvers.Add(copy);
                existing.Add(copy.Type + "|" + copy.Address);
            }
        });
    }

    public List<ResolverEntry> AvailablePresets()
    {
        var existing = _repo.State.Resolvers.Select(r => r.Type + "|" + r.Address).ToHashSet();
        return Defaults.DefaultResolvers().Where(r => !existing.Contains(r.Type + "|" + r.Address)).ToList();
    }

    // ------------------------------------------------------------------
    // Settings
    // ------------------------------------------------------------------

    public async Task UpdateSettingsAsync(Action<AppSettings> block, bool applyTheme = false)
    {
        await PersistAsync(s => block(s.Settings));
        if (applyTheme) ThemeManager.Apply(_repo.State.Settings.ThemeMode);
    }

    public Task SetThemeAsync(string mode) => UpdateSettingsAsync(s => s.ThemeMode = mode, applyTheme: true);

    public Task SetStrategyAsync(string wire) => UpdateSettingsAsync(s => s.Strategy = wire);

    public async Task RestoreDefaultsAsync()
    {
        await PersistAsync(s => s.Settings = new AppSettings());
        ThemeManager.Apply(_repo.State.Settings.ThemeMode);
        SettingsVm.SyncFromState();
        ShowMessage("Default settings restored (profiles and resolvers kept)");
    }

    // ------------------------------------------------------------------
    // Logs
    // ------------------------------------------------------------------

    private List<LogRowViewModel>? _logRowsCache;

    public string LogLevelFilter
    {
        get => _logLevelFilter;
        set { _logLevelFilter = value; _logRowsCache = null; RaiseAll(); }
    }

    public bool LogQueryEmpty => string.IsNullOrEmpty(_logQuery);

    public string LogQuery
    {
        get => _logQuery;
        set { _logQuery = value; _logRowsCache = null; RaiseAll(); }
    }

    public bool LogsPaused => _logs.Paused;

    public void ToggleLogsPaused()
    {
        _logs.Paused = !_logs.Paused;
        RaiseAll();
    }

    public void ClearLogs()
    {
        _logRowsCache = null;
        _logs.Clear();
    }

    public void SetLogSelection(string level, string query)
    {
        _logLevelFilter = level;
        _logQuery = query;
        RaiseAll();
    }

    // ------------------------------------------------------------------
    // Diagnostics
    // ------------------------------------------------------------------

    public string DiagnosticsTarget
    {
        get => _diagnosticsTarget;
        set { _diagnosticsTarget = value; PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(nameof(DiagnosticsTarget))); }
    }

    public async Task RunPingAsync(string? target = null)
    {
        if (_pinging) return;
        if (!_engine.HasEngine)
        {
            ShowMessage("Connect the tunnel before running diagnostics");
            return;
        }
        if (!string.IsNullOrWhiteSpace(target)) _diagnosticsTarget = target;
        _pinging = true;
        RaiseAll();
        try
        {
            var report = await _conn.PingAsync(new PingRequest
            {
                Target = (_diagnosticsTarget ?? "").Trim(),
                TimeoutMs = 8000,
                IncludeResolvers = true,
            });
            _pingReport = report;
            if (report == null) ShowMessage("Diagnostics unavailable");
        }
        finally
        {
            _pinging = false;
            RaiseAll();
        }
    }

    // ------------------------------------------------------------------
    // Profile export / import
    // ------------------------------------------------------------------

    public string ExportProfilesJson(IReadOnlyList<Profile>? profiles = null) =>
        _repo.ExportProfilesJson(profiles ?? _repo.State.Profiles);

    public string ExportProfilesShareString(IReadOnlyList<Profile>? profiles = null) =>
        _repo.ProfileShareString(profiles ?? _repo.State.Profiles);

    public async Task ImportProfilesAsync(string raw)
    {
        var (ok, payload, error) = _repo.DecodeProfiles(raw);
        if (!ok || payload == null)
        {
            ShowMessage("Import failed: " + (error ?? "invalid payload"));
            return;
        }
        if (payload.Profiles.Count == 0)
        {
            ShowMessage("Import failed: the payload contains no profiles");
            return;
        }
        var imported = 0;
        await PersistAsync(s =>
        {
            var usedResolverIds = s.Resolvers.Select(r => r.Id).ToHashSet();
            var resolverIdMap = new Dictionary<string, string>();
            foreach (var incoming in payload.Resolvers ?? new List<ResolverEntry>())
            {
                var existing = s.Resolvers.FirstOrDefault(r => r.Type == incoming.Type && r.Address == incoming.Address);
                if (existing != null)
                {
                    resolverIdMap[incoming.Id] = existing.Id;
                }
                else
                {
                    var freshId = usedResolverIds.Contains(incoming.Id) ? Ids.NewId() : incoming.Id;
                    var copy = incoming.Clone();
                    copy.Id = freshId;
                    s.Resolvers.Add(copy);
                    usedResolverIds.Add(freshId);
                    resolverIdMap[incoming.Id] = freshId;
                }
            }

            var usedProfileIds = s.Profiles.Select(p => p.Id).ToHashSet();
            var usedNames = s.Profiles.Select(p => p.Name).ToHashSet();
            var freshProfiles = new List<Profile>();
            foreach (var profile in payload.Profiles)
            {
                var mappedResolvers = profile.ResolverIds
                    .Select(id => resolverIdMap.TryGetValue(id, out var mapped) ? mapped : (usedResolverIds.Contains(id) ? id : null))
                    .Where(id => id != null)
                    .Select(id => id!)
                    .Distinct()
                    .ToList();
                var freshId = usedProfileIds.Contains(profile.Id) ? Ids.NewId() : profile.Id;
                usedProfileIds.Add(freshId);
                var baseName = string.IsNullOrWhiteSpace(profile.Name)
                    ? (string.IsNullOrWhiteSpace(profile.Domain) ? "Imported profile" : profile.Domain)
                    : profile.Name;
                var name = UniqueName(baseName, usedNames.Contains);
                usedNames.Add(name);
                var copy = profile.Clone();
                copy.Id = freshId;
                copy.Name = name;
                copy.ResolverIds = mappedResolvers;
                freshProfiles.Add(copy);
            }
            imported = freshProfiles.Count;
            s.Profiles.AddRange(freshProfiles);
            s.ActiveProfileId ??= freshProfiles.FirstOrDefault()?.Id;
        });
        ShowMessage($"Imported {imported} profile(s); existing profiles were kept");
    }

    // ------------------------------------------------------------------
    // Computed row / card properties (bound by the views)
    // ------------------------------------------------------------------

    private Dictionary<string, CloneSnapshot> SnapshotsById =>
        _telemetryData.Engine.Clones.GroupBy(c => c.Id).ToDictionary(g => g.Key, g => g.Last());

    public List<ProfileRow> ProfileRows
    {
        get
        {
            var s = _repo.State;
            return s.Profiles.Select(p => new ProfileRow
            {
                Id = p.Id,
                Profile = p,
                Name = p.Name,
                Domain = p.Domain,
                IsActive = s.ActiveProfileId == p.Id,
                Revealed = _revealedProfiles.Contains(p.Id),
                PublicKeyText = Fmt.MaskSecret(p.PublicKey, _revealedProfiles.Contains(p.Id)),
                SshLine = $"SSH {p.SshUser}@{Fallback(p.SshHost, "server")}:{p.SshPort}",
                HasPassword = !string.IsNullOrWhiteSpace(p.SshPassword),
                PasswordText = Fmt.MaskSecret(p.SshPassword, _revealedProfiles.Contains(p.Id)),
                HasPrivateKey = !string.IsNullOrWhiteSpace(p.SshPrivateKey),
                PrivateKeyText = Fmt.MaskSecret(p.SshPrivateKey, _revealedProfiles.Contains(p.Id)),
                HasNotes = !string.IsNullOrWhiteSpace(p.Notes),
                Notes = p.Notes,
                ResolverLine = ResolverLine(s, p),
                SpawnedCount = s.Clones.Count(c => c.ProfileId == p.Id),
            }).ToList();
        }
    }

    private static string Fallback(string? value, string fallback) => string.IsNullOrWhiteSpace(value) ? fallback : value;

    private static string ResolverLine(AppState s, Profile p)
    {
        var names = s.Resolvers.Where(r => p.ResolverIds.Contains(r.Id))
            .Select(r => string.IsNullOrWhiteSpace(r.Name) ? r.Address : r.Name)
            .ToList();
        return names.Count == 0 ? "Default resolvers: all enabled" : "Resolvers: " + string.Join(", ", names);
    }

    public List<CloneRow> CloneRows
    {
        get
        {
            var s = _repo.State;
            var snapshots = SnapshotsById;
            var resolved = EngineConfigFactory.Resolve(s).ToDictionary(r => r.Spec.Id);
            var rows = new List<CloneRow>(s.Clones.Count);
            foreach (var spec in s.Clones)
            {
                snapshots.TryGetValue(spec.Id, out var snap);
                resolved.TryGetValue(spec.Id, out var info);
                var state = snap?.State ?? (spec.Enabled ? "stopped" : "disabled");
                var resolverNames = "";
                if (info != null && info.Resolvers.Count > 0)
                {
                    var first = info.Resolvers[0];
                    var preferred = string.IsNullOrWhiteSpace(first.Name) ? first.Address : first.Name;
                    resolverNames = info.Resolvers.Count > 1 ? $"{preferred} +{info.Resolvers.Count - 1} fallback" : preferred;
                }
                rows.Add(new CloneRow
                {
                    Id = spec.Id,
                    Spec = spec,
                    Name = spec.Name,
                    Enabled = spec.Enabled,
                    Subtitle = $"{info?.Profile?.Name ?? "missing profile"} · {(string.IsNullOrWhiteSpace(info?.Domain) ? "no domain" : info!.Domain)}",
                    State = state,
                    StateLabel = Fmt.StateLabel(state),
                    StateKind = StateKind(state),
                    RttText = "RTT " + Fmt.Rtt(snap?.LatencyMs ?? 0),
                    ConnsText = $"conns {snap?.ActiveConns ?? 0}/{snap?.TotalConns ?? 0}",
                    UptimeText = "up " + Fmt.Duration(snap?.UptimeMs ?? 0),
                    PriorityText = $"prio {spec.Priority} · w{spec.Weight}",
                    TrafficText = $"TX {Fmt.Bytes(snap?.TxBytes ?? 0)} · RX {Fmt.Bytes(snap?.RxBytes ?? 0)} · {Fmt.Rate((snap?.TxBps ?? 0) + (snap?.RxBps ?? 0))}",
                    ResolverNames = resolverNames,
                    HasResolverNames = resolverNames.Length > 0,
                    LastError = snap?.LastError ?? "",
                    HasError = !string.IsNullOrWhiteSpace(snap?.LastError),
                    PoolText = $"{spec.ResolverIds.Count} resolver(s) in pool",
                });
            }
            return rows;
        }
    }

    public static string StateKind(string state) => state switch
    {
        "healthy" => "healthy",
        "degraded" or "connecting" or "reconnecting" => "warn",
        "quarantined" or "error" => "error",
        "stopped" => "info",
        _ => "neutral",
    };

    public List<ResolverRow> ResolverRows
    {
        get
        {
            var rttByAddress = _pingReport?.Resolvers.GroupBy(r => r.Address).ToDictionary(g => g.Key, g => g.Last())
                               ?? new Dictionary<string, PingResolver>();
            return _repo.State.Resolvers.Select(r =>
            {
                rttByAddress.TryGetValue(r.Address, out var probe);
                return new ResolverRow
                {
                    Id = r.Id,
                    Resolver = r,
                    Name = r.Name,
                    Address = r.Address,
                    TypeUpper = r.Type.ToUpperInvariant(),
                    Enabled = r.Enabled,
                    ProbeText = probe != null
                        ? $"Last probe: {Fmt.Rtt(probe.RttMs)}{(probe.Ok ? "" : " · " + probe.Error)}"
                        : "Not probed yet — run diagnostics to measure RTT.",
                };
            }).ToList();
        }
    }

    public List<DashboardCloneRow> DashboardClones
    {
        get
        {
            var state = _repo.State;
            var snapshots = SnapshotsById;
            var resolved = EngineConfigFactory.Resolve(state).ToDictionary(r => r.Spec.Id);
            var rows = new List<DashboardCloneRow>(state.Clones.Count + snapshots.Count);
            foreach (var spec in state.Clones.OrderBy(c => c.Name, StringComparer.OrdinalIgnoreCase))
            {
                snapshots.TryGetValue(spec.Id, out var snap);
                resolved.TryGetValue(spec.Id, out var info);
                string stateWire;
                string stateLabel;
                string stateKind;
                if (snap != null && !string.IsNullOrEmpty(snap.State))
                {
                    stateWire = snap.State;
                    stateLabel = Fmt.StateLabel(snap.State);
                    stateKind = StateKind(snap.State);
                }
                else if (!spec.Enabled)
                {
                    stateWire = "disabled";
                    stateLabel = "Disabled";
                    stateKind = "neutral";
                }
                else
                {
                    stateWire = "stopped";
                    stateLabel = Vpn.Phase == VpnPhase.Connected ? "Starting" : "Idle";
                    stateKind = Vpn.Phase == VpnPhase.Connected ? "warn" : "neutral";
                }

                var running = snap != null && snap.State is "healthy" or "degraded";
                var preferred = info?.Resolvers.FirstOrDefault();
                var resolverName = preferred == null ? "No resolver" : (string.IsNullOrWhiteSpace(preferred.Name) ? preferred.Address : preferred.Name);
                var subText = running
                    ? $"{(string.IsNullOrWhiteSpace(snap!.Resolver) ? resolverName : snap.Resolver)} · {Fmt.Rtt(snap.LatencyMs)}"
                    : $"{info?.Profile?.Name ?? "Missing profile"} · {(string.IsNullOrWhiteSpace(info?.Domain) ? "no domain" : info!.Domain)}";
                var trafficText = snap != null && snap.State is "healthy" or "degraded" or "connecting" or "reconnecting" or "quarantined"
                    ? $"{Fmt.Bytes(snap.TotalBytes)} · {Fmt.Rate(snap.TxBps + snap.RxBps)}"
                    : resolverName;
                rows.Add(new DashboardCloneRow
                {
                    Id = spec.Id,
                    Name = spec.Name,
                    State = stateWire,
                    StateLabel = stateLabel,
                    StateKind = stateKind,
                    SubText = subText,
                    TrafficText = trafficText,
                });
            }
            return rows;
        }
    }

    public List<LogRowViewModel> LogRows
    {
        get
        {
            // Cached so the 800 ms telemetry tick does not rebuild/replace the
            // ListBox items (which would reset the scroll position).
            if (_logRowsCache != null) return _logRowsCache;
            var items = _logs.Filtered(_logLevelFilter, _logQuery);
            _logRowsCache = items.Select(l =>
            {
                var level = NormalizeLevel(l.Level);
                return new LogRowViewModel
                {
                    Level = level,
                    LineText = $"{Fmt.LogTime(l.T)} {char.ToUpperInvariant(level[0])} [{l.Scope}] {l.Msg}",
                };
            }).ToList();
            return _logRowsCache;
        }
    }

    private static string NormalizeLevel(string level) => level.ToLowerInvariant() switch
    {
        "debug" => "debug",
        "warn" or "warning" => "warn",
        "error" => "error",
        _ => "info",
    };

    public int LogLineCount => LogRows.Count;

    // ------------------------------------------------------------------
    // Dashboard / sidebar formatted properties
    // ------------------------------------------------------------------

    public bool IsVpnActive => Vpn.IsActive;
    public bool IsVpnConnected => Vpn.Phase == VpnPhase.Connected;
    public bool IsConnecting => Vpn.Phase == VpnPhase.Connecting;
    public bool IsVpnError => Vpn.Phase == VpnPhase.Error;
    public bool HasProfiles => State.Profiles.Count > 0;
    public bool HasNoProfiles => State.Profiles.Count == 0;
    public bool HasClones => State.Clones.Count > 0;
    public bool HasNoClones => State.Clones.Count == 0;
    public string ConnectButtonText => IsVpnActive ? "Disconnect" : "Connect";
    public string SidebarConnectText => IsVpnActive ? "Disconnect" : "Connect";

    public string VpnStatusTitle => Vpn.Phase switch
    {
        VpnPhase.Connected => "Connected",
        VpnPhase.Connecting => "Connecting…",
        VpnPhase.Error => "Connection error",
        _ => "Disconnected",
    };

    public string VpnStatusSubtitle
    {
        get
        {
            switch (Vpn.Phase)
            {
                case VpnPhase.Connected:
                    var now = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();
                    return $"Session active for {Fmt.Duration(now - Vpn.Since)} · {Vpn.CloneCount} tunnel{(Vpn.CloneCount == 1 ? "" : "s")}";
                case VpnPhase.Connecting:
                    return "Negotiating the DNS tunnel and SSH session…";
                case VpnPhase.Error:
                    return Vpn.Message;
                default:
                    var enabled = State.Clones.Count(c => c.Enabled);
                    return $"{State.Profiles.Count} profile{(State.Profiles.Count == 1 ? "" : "s")} · {enabled} of {State.Clones.Count} tunnel{(State.Clones.Count == 1 ? "" : "s")} enabled";
            }
        }
    }

    public string SidebarStatusTitle => VpnStatusTitle;
    public string SidebarStatusDetail => Vpn.Phase switch
    {
        VpnPhase.Connected => $"↑ {TxRateText}  ↓ {RxRateText}",
        VpnPhase.Connecting => "Establishing tunnel…",
        VpnPhase.Error => "Connection error",
        _ => Options.TrafficMode(Settings.TrafficMode).Label,
    };
    public string SidebarStatusKind => Vpn.Phase switch
    {
        VpnPhase.Connected => "healthy",
        VpnPhase.Connecting => "warn",
        VpnPhase.Error => "error",
        _ => "neutral",
    };

    public string ModeLabel => Options.TrafficMode(Settings.TrafficMode).Label;
    public string ModeDescription => Options.TrafficMode(Settings.TrafficMode).Description;
    public string StrategyLabel => Options.Strategy(Settings.Strategy).Label;
    public string StrategyDescription => Options.Strategy(Settings.Strategy).Description;
    public string SocksLabel => $"socks {(_telemetryData.Engine.SocksAddr is { Length: > 0 } s ? s : $"127.0.0.1:{Settings.SocksPort}")}";
    public string MtuLabel => $"MTU {Settings.Mtu}";
    public string SocksEndpoint => _telemetryData.Engine.SocksAddr is { Length: > 0 } s ? s : $"127.0.0.1:{Settings.SocksPort}";
    public string HttpEndpoint => $"127.0.0.1:{Math.Clamp(Settings.SocksPort, 1024, 65534) + 1}";

    private bool UsingTunnelCounters => Telemetry.TunRunning;
    public double TxBps => UsingTunnelCounters ? Telemetry.TunTxBps : _telemetryData.Engine.TxBps;
    public double RxBps => UsingTunnelCounters ? Telemetry.TunRxBps : _telemetryData.Engine.RxBps;
    public long TxBytes => UsingTunnelCounters ? Telemetry.TunTxBytes : _telemetryData.Engine.TotalTxBytes;
    public long RxBytes => UsingTunnelCounters ? Telemetry.TunRxBytes : _telemetryData.Engine.TotalRxBytes;

    public string TxRateText => Fmt.Rate(TxBps);
    public string RxRateText => Fmt.Rate(RxBps);
    public string TotalRateText => Fmt.Rate(TxBps + RxBps);
    public string TxBytesText => Fmt.Bytes(TxBytes);
    public string RxBytesText => Fmt.Bytes(RxBytes);
    public string TotalBytesText => Fmt.Bytes(TxBytes + RxBytes);
    public string TotalConnsSub => $"{Fmt.Count(_telemetryData.Engine.TotalConns)} total";
    public string ActiveClonesText => _telemetryData.Engine.Active.ToString();
    public string HealthyClonesSub => $"{_telemetryData.Engine.Healthy} healthy";
    public string HealthyTunnelsText => _telemetryData.Engine.Healthy.ToString();
    public string TotalTunnelsText => _telemetryData.Engine.Total.ToString();
    public string OpenConnsText => Fmt.Count(_telemetryData.Engine.ActiveConns);
    public string TotalConnsText => Fmt.Count(_telemetryData.Engine.TotalConns);
    public string UdpgwPinnedText => string.IsNullOrWhiteSpace(_telemetryData.Engine.Udpgw.PinnedCloneName) ? "Idle" : _telemetryData.Engine.Udpgw.PinnedCloneName;
    public string TrafficSubtitle => Settings.TrafficMode == "tun" ? "All system traffic through the tunnel" : "Traffic relayed through the local proxy";
    public string ClonesSectionSubtitle => Vpn.Phase == VpnPhase.Connected
        ? $"{_telemetryData.Engine.Clones.Count(c => c.Enabled)} enabled · {_telemetryData.Engine.Clones.Count(c => c.State == "healthy")} healthy"
        : $"{State.Clones.Count(c => c.Enabled)} enabled · {State.Clones.Count} configured";
    public bool HasDashboardClones => State.Clones.Count > 0 || _telemetryData.Engine.Clones.Count > 0;
    public bool HasNoDashboardClones => !HasDashboardClones;
    public string SidebarStrategyLine => "Balancing: " + StrategyLabel;
    public bool HasResolvers => State.Resolvers.Count > 0;
    public bool HasNoResolvers => State.Resolvers.Count == 0;
    public List<ResolverEntry> AvailablePresetsList => AvailablePresets();
    public bool HasAvailablePresets => AvailablePresets().Count > 0;

    // Settings screen current values (so views can highlight the active choice)
    public string ThemeModeWire => string.IsNullOrWhiteSpace(Settings.ThemeMode) ? "system" : Settings.ThemeMode;
    public string StrategyWire => Options.Strategy(Settings.Strategy).Wire;
    public string LogLevelWire => _logsLevelWire;
    private string _logsLevelWire => string.IsNullOrWhiteSpace(Settings.LogLevel) ? "info" : Settings.LogLevel;
    public string UtlsWire => SettingsVm.Utls;
    public string CipherWire => SettingsVm.Cipher;
    public string TrafficModeWire => SettingsVm.TrafficMode;
    public string TextBufferSummary => $"{Settings.SendBufferKb}/{Settings.RecvBufferKb} KiB";
    public string DashboardStatusLine => $"{Options.Strategy(Settings.Strategy).Label} · {ModeLabel}";
    public string ProxyHint => Settings.TrafficMode == "tun"
        ? $"TUN mode routes all system IPv4 traffic through the Wintun adapter. DNS and UDP use the UDP gateway; adapter {TunAdapterText}."
        : $"System proxy {(Vpn.Phase == VpnPhase.Connected && Settings.ManageSystemProxy ? "is active" : "is not applied")}. Applications that honour the Windows proxy use HTTP {HttpEndpoint}; SOCKS5 is available at {SocksEndpoint}.";
    public string ElevationHint => _conn.IsElevated ? "Administrator (requested at launch)" : "Not elevated — restart as administrator";
    public string TunAdapterText => string.IsNullOrWhiteSpace(_conn.ActiveTunAdapter) ? "not active" : _conn.ActiveTunAdapter!;
    public string ModeWarning => Settings.TrafficMode == "tun" && !Settings.UdpgwEnabled
        ? "The UDP gateway is disabled. TUN mode requires it for DNS resolution and UDP traffic; only TCP connections will succeed."
        : "";
    public bool HasModeWarning => ModeWarning.Length > 0;
    public string AuditVersion => AppPaths.DisplayVersion;
    public string AppVersionText => "Version " + AppPaths.DisplayVersion;
    public string EngineVersion => string.IsNullOrWhiteSpace(_telemetryData.Engine.Version) ? AppPaths.DisplayVersion : _telemetryData.Engine.Version;

    // More / About
    public string ToolsAboutLine => "Multi-tunnel dnstt + SSH + SOCKS5 client with UDP gateway and Wintun TUN support";

    // ------------------------------------------------------------------
    // Diagnostics properties
    // ------------------------------------------------------------------

    public bool HasPingReport => _pingReport != null;
    public bool CanRunPing => !_pinging;
    public string PingButtonText => _pinging ? "Probing…" : "Run diagnostics";
    public string LogsPauseButtonText => _logs.Paused ? "▶  Resume" : "Ⅱ  Pause";
    public string PingOverallTitle => _pingReport == null ? "" : (_pingReport.Overall.Ok ? "Reachable" : "Unreachable");
    public string PingOverallMessage => _pingReport?.Message ?? "";
    public string PingOverallRtt => Fmt.Rtt(_pingReport?.Overall.RttMs ?? 0);
    public string PingOverallKind => _pingReport?.Overall.Ok == true ? "healthy" : "error";
    public string PingTargetText => _pingReport?.Target ?? "";
    public string PingDurationText => $"{_pingReport?.DurationMs ?? 0} ms";
    public bool HasPingClones => _pingReport is { Clones.Count: > 0 };
    public bool HasPingResolvers => _pingReport is { Resolvers.Count: > 0 };

    public List<PingCloneRow> PingCloneRows => _pingReport?.Clones.Select(c => new PingCloneRow
    {
        Id = c.Id,
        Name = c.Name,
        StateLabel = Fmt.StateLabel(string.IsNullOrWhiteSpace(c.State) ? (c.Ok ? "healthy" : "quarantined") : c.State),
        StateKind = StateKind(string.IsNullOrWhiteSpace(c.State) ? (c.Ok ? "healthy" : "quarantined") : c.State),
        Ok = c.Ok,
        ResultText = c.Ok ? Fmt.Rtt(c.RttMs) : "failed",
        Error = c.Error,
        HasError = !c.Ok && !string.IsNullOrWhiteSpace(c.Error),
        ErrorBrushKey = c.Ok ? "SuccessBrush" : "ErrorBrush",
    }).ToList() ?? new List<PingCloneRow>();

    public List<PingResolverRow> PingResolverRows => _pingReport?.Resolvers.Select(r => new PingResolverRow
    {
        Id = r.Id,
        Name = r.Name,
        SubText = $"{r.Type.ToUpperInvariant()} · {r.Address}",
        Ok = r.Ok,
        ResultText = r.Ok ? Fmt.Rtt(r.RttMs) : "fail",
        Error = r.Error,
        HasError = !r.Ok && !string.IsNullOrWhiteSpace(r.Error),
        ResultBrushKey = r.Ok ? "SuccessBrush" : "ErrorBrush",
    }).ToList() ?? new List<PingResolverRow>();

    public UdpGwSnapshot UdpgwSnapshot => _telemetryData.Engine.Udpgw;
    public string UdpgwEnabledText => UdpgwSnapshot.Enabled ? "yes" : "no";
    public string UdpgwPinnedTextLong => string.IsNullOrWhiteSpace(UdpgwSnapshot.PinnedCloneName) ? "not pinned yet" : UdpgwSnapshot.PinnedCloneName;
    public string UdpgwDatagramsText => Fmt.Count(UdpgwSnapshot.Datagrams);
    public string UdpgwFailoversText => Fmt.Count(UdpgwSnapshot.Failovers);
    public string UdpgwActiveSessionsText => UdpgwSnapshot.ActiveSessions.ToString();
    public string UdpgwLocalBridgeText => string.IsNullOrWhiteSpace(UdpgwSnapshot.LocalAddr) ? $"127.0.0.1:{Settings.UdpgwPort}" : UdpgwSnapshot.LocalAddr;
    public string UdpgwLastError => UdpgwSnapshot.LastError;
    public bool HasUdpgwError => !string.IsNullOrWhiteSpace(UdpgwSnapshot.LastError);

    public void Dispose()
    {
        if (_disposed) return;
        _disposed = true;
        _telemetry.Updated -= OnTelemetryUpdated;
        _logs.Changed -= OnLogsChanged;
        _conn.StateChanged -= OnConnectionStateChanged;
    }
}

// ---------------------------------------------------------------------------
// Row view models
// ---------------------------------------------------------------------------

public sealed class ProfileRow
{
    public string Id { get; init; } = "";
    public Profile Profile { get; init; } = new();
    public string Name { get; init; } = "";
    public string Domain { get; init; } = "";
    public bool IsActive { get; init; }
    public bool Revealed { get; init; }
    public string PublicKeyText { get; init; } = "";
    public string SshLine { get; init; } = "";
    public bool HasPassword { get; init; }
    public string PasswordText { get; init; } = "";
    public bool HasPrivateKey { get; init; }
    public string PrivateKeyText { get; init; } = "";
    public bool HasNotes { get; init; }
    public string Notes { get; init; } = "";
    public string ResolverLine { get; init; } = "";
    public int SpawnedCount { get; init; }
    public string Spawn1 => Id + "|1";
    public string Spawn3 => Id + "|3";
    public string Spawn5 => Id + "|5";
}

public sealed class CloneRow
{
    public string Id { get; init; } = "";
    public CloneSpec Spec { get; init; } = new();
    public string Name { get; init; } = "";
    public bool Enabled { get; init; }
    public string Subtitle { get; init; } = "";
    public string State { get; init; } = "";
    public string StateLabel { get; init; } = "";
    public string StateKind { get; init; } = "neutral";
    public string RttText { get; init; } = "";
    public string ConnsText { get; init; } = "";
    public string UptimeText { get; init; } = "";
    public string PriorityText { get; init; } = "";
    public string TrafficText { get; init; } = "";
    public string ResolverNames { get; init; } = "";
    public bool HasResolverNames { get; init; }
    public string LastError { get; init; } = "";
    public bool HasError { get; init; }
    public string PoolText { get; init; } = "";
}

public sealed class ResolverRow
{
    public string Id { get; init; } = "";
    public ResolverEntry Resolver { get; init; } = new();
    public string Name { get; init; } = "";
    public string Address { get; init; } = "";
    public string TypeUpper { get; init; } = "";
    public bool Enabled { get; init; }
    public string ProbeText { get; init; } = "";
}

public sealed class DashboardCloneRow
{
    public string Id { get; init; } = "";
    public string Name { get; init; } = "";
    public string State { get; init; } = "";
    public string StateLabel { get; init; } = "";
    public string StateKind { get; init; } = "neutral";
    public string SubText { get; init; } = "";
    public string TrafficText { get; init; } = "";
}

public sealed class LogRowViewModel
{
    public string Level { get; init; } = "info";
    public string LineText { get; init; } = "";
}

public sealed class PingCloneRow
{
    public string Id { get; init; } = "";
    public string Name { get; init; } = "";
    public string StateLabel { get; init; } = "";
    public string StateKind { get; init; } = "neutral";
    public bool Ok { get; init; }
    public string ResultText { get; init; } = "";
    public string Error { get; init; } = "";
    public bool HasError { get; init; }
    public string ErrorBrushKey { get; init; } = "SuccessBrush";
}

public sealed class PingResolverRow
{
    public string Id { get; init; } = "";
    public string Name { get; init; } = "";
    public string SubText { get; init; } = "";
    public bool Ok { get; init; }
    public string ResultText { get; init; } = "";
    public string Error { get; init; } = "";
    public bool HasError { get; init; }
    public string ResultBrushKey { get; init; } = "SuccessBrush";
}
