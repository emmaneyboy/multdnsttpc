using System.IO;
using System.Text;
using System.Text.Json;
using MultDnstt.Models;

namespace MultDnstt.Services;

/// <summary>
/// Single source of truth for profiles, resolvers, clones and settings,
/// persisted as one JSON document in %APPDATA%\MultDnstt\state.json.
/// The schema is byte-compatible with Android's AppState JSON.
/// </summary>
public sealed class AppRepository
{
    private readonly SemaphoreSlim _mutex = new(1, 1);
    public AppState State { get; private set; } = new();
    public string StatePath { get; }

    public AppRepository(string? statePath = null)
    {
        StatePath = statePath ?? AppPaths.StateFile;
        Load();
    }

    private void Load()
    {
        AppState? restored = null;
        try
        {
            if (File.Exists(StatePath))
            {
                var raw = File.ReadAllText(StatePath, Encoding.UTF8);
                restored = Json.Deserialize<AppState>(raw);
            }
        }
        catch
        {
            restored = null;
        }
        var state = restored ?? new AppState();
        if (state.Resolvers == null || state.Resolvers.Count == 0) state.Resolvers = Defaults.DefaultResolvers();
        state.Profiles ??= new();
        state.Clones ??= new();
        state.Settings ??= new AppSettings();
        state.RecentLinks ??= new();
        State = state;
    }

    /// <summary>Applies an in-place mutation and persists the state document.</summary>
    public async Task MutateAsync(Action<AppState> transform)
    {
        await _mutex.WaitAsync().ConfigureAwait(false);
        try
        {
            transform(State);
            await SaveLockedAsync().ConfigureAwait(false);
        }
        finally
        {
            _mutex.Release();
        }
    }

    public async Task ReplaceAsync(AppState state)
    {
        await _mutex.WaitAsync().ConfigureAwait(false);
        try
        {
            State = state;
            await SaveLockedAsync().ConfigureAwait(false);
        }
        finally
        {
            _mutex.Release();
        }
    }

    private async Task SaveLockedAsync()
    {
        try
        {
            var json = Json.Serialize(State);
            var tmp = StatePath + ".tmp";
            await File.WriteAllTextAsync(tmp, json, new UTF8Encoding(false)).ConfigureAwait(false);
            File.Move(tmp, StatePath, overwrite: true);
        }
        catch
        {
            // Persistence must never crash the UI thread.
        }
    }

    // ------------------------------------------------------------------
    // Profile export / import (identical wire format to Android)
    // ------------------------------------------------------------------

    public string ExportProfilesJson(IReadOnlyList<Profile> profiles) =>
        Json.Serialize(new ProfileExport { Profiles = profiles.ToList() }, pretty: true);

    public string ProfileShareString(IReadOnlyList<Profile> profiles)
    {
        var json = ExportProfilesJson(profiles);
        var encoded = Convert.ToBase64String(Encoding.UTF8.GetBytes(json))
            .Replace('+', '-').Replace('/', '_');
        return "multdnstt://profile/" + encoded;
    }

    /// <summary>
    /// Parses a profile export, legacy full-config backup or raw AppState.
    /// Only profiles (and legacy resolver definitions) are returned.
    /// </summary>
    public (bool Ok, ImportedProfiles? Payload, string? Error) DecodeProfiles(string raw)
    {
        try
        {
            var trimmed = raw.Trim();
            string payload;
            if (trimmed.StartsWith("multdnstt://profile/", StringComparison.Ordinal))
                payload = DecodeBase64(trimmed["multdnstt://profile/".Length..]);
            else if (trimmed.StartsWith("multdnstt://config/", StringComparison.Ordinal))
                payload = DecodeBase64(trimmed["multdnstt://config/".Length..]);
            else
                payload = trimmed;

            using var doc = JsonDocument.Parse(payload);
            var root = doc.RootElement;
            if (root.ValueKind != JsonValueKind.Object) throw new InvalidOperationException("payload is not a JSON object");

            if (root.TryGetProperty("schemaVersion", out _))
            {
                var state = Json.Deserialize<AppState>(payload) ?? throw new InvalidOperationException("invalid state");
                return (true, new ImportedProfiles { Profiles = state.Profiles ?? new(), Resolvers = state.Resolvers ?? new() }, null);
            }
            if (root.TryGetProperty("state", out _))
            {
                var backup = Json.Deserialize<AppBackup>(payload) ?? throw new InvalidOperationException("invalid backup");
                var state = backup.State ?? new AppState();
                return (true, new ImportedProfiles { Profiles = state.Profiles ?? new(), Resolvers = state.Resolvers ?? new() }, null);
            }
            if (root.TryGetProperty("profiles", out _))
            {
                var export = Json.Deserialize<ProfileExport>(payload) ?? throw new InvalidOperationException("invalid profile export");
                return (true, new ImportedProfiles { Profiles = export.Profiles ?? new() }, null);
            }
            return (false, null, "payload does not contain any profiles");
        }
        catch (Exception ex)
        {
            return (false, null, ex.Message);
        }
    }

    private static string DecodeBase64(string payload)
    {
        try
        {
            var normalized = payload.Replace('-', '+').Replace('_', '/');
            var padded = normalized.PadRight(normalized.Length + (4 - normalized.Length % 4) % 4, '=');
            return Encoding.UTF8.GetString(Convert.FromBase64String(padded));
        }
        catch
        {
            return Encoding.UTF8.GetString(Convert.FromBase64String(payload));
        }
    }
}
