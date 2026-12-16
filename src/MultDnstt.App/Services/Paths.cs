using System.IO;
using System.Reflection;
using System.Text.Encodings.Web;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace MultDnstt.Services;

public static class AppPaths
{
    public const string ProductName = "multdnstt";

    /// <summary>Marketing / installer version (three-part).</summary>
    public static string DisplayVersion
    {
        get
        {
            var v = typeof(AppPaths).Assembly.GetName().Version ?? new Version(1, 1, 0);
            return $"{v.Major}.{v.Minor}.{v.Build}";
        }
    }

    public static string AppDataDir
    {
        get
        {
            var dir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), ProductName);
            Directory.CreateDirectory(dir);
            return dir;
        }
    }

    public static string StateFile => Path.Combine(AppDataDir, "state.json");
    public static string ProxyBackupFile => Path.Combine(AppDataDir, "proxy_backup.json");
    public static string CrashLogFile => Path.Combine(AppDataDir, "crash.log");
    public static string EngineCacheDir
    {
        get
        {
            var baseDir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), ProductName, "engine");
            var dir = Path.Combine(baseDir, DisplayVersion);
            Directory.CreateDirectory(dir);
            return dir;
        }
    }

    /// <summary>Path of the sidecar executable next to the app (unpackaged layout).</summary>
    public static string LooseEngineExe => Path.Combine(AppContext.BaseDirectory, "engine", "multdnstt-engine.exe");

    private static readonly object ExtractLock = new();
    private static string? _resolvedEngineExe;

    /// <summary>
    /// Returns the sidecar path. Prefers an engine folder next to the app (local
    /// development layout); otherwise extracts the embedded sidecar and
    /// wintun.dll into %LOCALAPPDATA%\multdnstt\engine\&lt;version&gt; once.
    /// </summary>
    public static string ResolveEngineExe()
    {
        lock (ExtractLock)
        {
            if (_resolvedEngineExe != null && File.Exists(_resolvedEngineExe)) return _resolvedEngineExe;

            if (File.Exists(LooseEngineExe))
            {
                _resolvedEngineExe = LooseEngineExe;
                return _resolvedEngineExe;
            }

            var dir = EngineCacheDir;
            var enginePath = Path.Combine(dir, "multdnstt-engine.exe");
            ExtractIfNeeded("multdnstt-engine.exe", enginePath);
            ExtractIfNeeded("wintun.dll", Path.Combine(dir, "wintun.dll"));
            _resolvedEngineExe = enginePath;
            return enginePath;
        }
    }

    private static void ExtractIfNeeded(string resourceName, string destination)
    {
        var asm = Assembly.GetExecutingAssembly();
        using var stream = asm.GetManifestResourceStream(resourceName)
                           ?? throw new FileNotFoundException($"embedded resource '{resourceName}' is missing from the application build");
        var expectedLength = stream.Length;
        if (File.Exists(destination) && new FileInfo(destination).Length == expectedLength) return;

        var tmp = destination + "." + Guid.NewGuid().ToString("N") + ".tmp";
        try
        {
            using (var file = new FileStream(tmp, FileMode.CreateNew, FileAccess.Write, FileShare.None))
            {
                stream.CopyTo(file);
            }
            File.Move(tmp, destination, overwrite: true);
        }
        finally
        {
            try { if (File.Exists(tmp)) File.Delete(tmp); } catch { /* ignore */ }
        }
    }
}

public static class Json
{
    public static readonly JsonSerializerOptions Options = new()
    {
        PropertyNamingPolicy = JsonNamingPolicy.CamelCase,
        PropertyNameCaseInsensitive = true,
        DefaultIgnoreCondition = JsonIgnoreCondition.Never,
        NumberHandling = JsonNumberHandling.AllowReadingFromString,
        Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping,
    };

    public static readonly JsonSerializerOptions Pretty = new(Options) { WriteIndented = true };

    public static string Serialize<T>(T value, bool pretty = false) =>
        JsonSerializer.Serialize(value, pretty ? Pretty : Options);

    public static T? Deserialize<T>(string json) => JsonSerializer.Deserialize<T>(json, Options);

    public static bool TryDeserialize<T>(string json, out T? value)
    {
        try
        {
            value = JsonSerializer.Deserialize<T>(json, Options);
            return value != null;
        }
        catch
        {
            value = default;
            return false;
        }
    }
}
