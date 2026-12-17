using System.IO;
using System.Runtime.InteropServices;
using Microsoft.Win32;

namespace MultDnstt.Services;

public sealed class ProxyBackup
{
    public bool ProxyEnable { get; set; }
    public string ProxyServer { get; set; } = "";
    public string ProxyOverride { get; set; } = "";
    public string AutoConfigUrl { get; set; } = "";
    public bool HadAutoConfigUrl { get; set; }
    public int AppliedPort { get; set; }
    public long SavedAt { get; set; }
}

/// <summary>
/// Applies and restores the per-user Windows (WinINET) proxy settings used by
/// system-proxy mode. The previous values are written to proxy_backup.json
/// before anything is changed, so a crash cannot leave the machine pointing at
/// a dead local proxy: the next launch restores the backup automatically.
/// </summary>
public sealed class SystemProxyService
{
    private const string KeyPath = @"Software\Microsoft\Windows\CurrentVersion\Internet Settings";
    private const int InternetOptionSettingsChanged = 39;
    private const int InternetOptionRefresh = 37;

    [DllImport("wininet.dll", SetLastError = true)]
    private static extern bool InternetSetOption(IntPtr hInternet, int dwOption, IntPtr lpBuffer, int dwBufferLength);

    private static void NotifyWinInet()
    {
        _ = InternetSetOption(IntPtr.Zero, InternetOptionSettingsChanged, IntPtr.Zero, 0);
        _ = InternetSetOption(IntPtr.Zero, InternetOptionRefresh, IntPtr.Zero, 0);
    }

    private static string? ReadString(RegistryKey key, string name)
    {
        var value = key.GetValue(name);
        return value switch
        {
            null => null,
            string s => s,
            string[] arr => string.Join(";", arr),
            _ => value.ToString(),
        };
    }

    public string BackupPath { get; }

    public SystemProxyService(string? backupPath = null)
    {
        BackupPath = backupPath ?? AppPaths.ProxyBackupFile;
    }

    public bool HasBackup => File.Exists(BackupPath);

    public ProxyBackup? ReadBackup()
    {
        try
        {
            return HasBackup ? Json.Deserialize<ProxyBackup>(File.ReadAllText(BackupPath)) : null;
        }
        catch
        {
            return null;
        }
    }

    private void WriteBackup(ProxyBackup backup)
    {
        var tmp = BackupPath + ".tmp";
        File.WriteAllText(tmp, Json.Serialize(backup, pretty: true));
        File.Move(tmp, BackupPath, overwrite: true);
    }

    /// <summary>Points the Windows system proxy at the local HTTP bridge.</summary>
    public bool Apply(int httpPort, LogStore logs)
    {
        try
        {
            using var key = Registry.CurrentUser.OpenSubKey(KeyPath, writable: true)
                            ?? throw new InvalidOperationException("Internet Settings key not found");

            var backup = ReadBackup();
            if (backup == null)
            {
                var autoConfig = ReadString(key, "AutoConfigURL") ?? "";
                backup = new ProxyBackup
                {
                    ProxyEnable = Convert.ToInt32(key.GetValue("ProxyEnable", 0)) != 0,
                    ProxyServer = ReadString(key, "ProxyServer") ?? "",
                    ProxyOverride = ReadString(key, "ProxyOverride") ?? "",
                    AutoConfigUrl = autoConfig,
                    HadAutoConfigUrl = autoConfig.Length > 0,
                    SavedAt = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                };
            }
            backup.AppliedPort = httpPort;
            WriteBackup(backup);

            key.SetValue("ProxyEnable", 1, RegistryValueKind.DWord);
            key.SetValue("ProxyServer", $"127.0.0.1:{httpPort}", RegistryValueKind.String);
            key.SetValue("ProxyOverride", "<local>;localhost;127.0.0.1;::1", RegistryValueKind.String);
            // A PAC URL takes precedence over the manual proxy, so it must be
            // cleared while our proxy is active (it is restored from the backup).
            if (backup.HadAutoConfigUrl) key.DeleteValue("AutoConfigURL", throwOnMissingValue: false);
            NotifyWinInet();
            logs.Local("info", "proxy", $"Windows system proxy set to 127.0.0.1:{httpPort} (previous settings backed up)");
            return true;
        }
        catch (Exception ex)
        {
            logs.Local("warn", "proxy", $"could not set Windows system proxy: {ex.Message}");
            return false;
        }
    }

    /// <summary>Restores the settings saved by <see cref="Apply"/> and removes the backup.</summary>
    public bool Restore(LogStore logs)
    {
        var backup = ReadBackup();
        if (backup == null)
        {
            try { if (File.Exists(BackupPath)) File.Delete(BackupPath); } catch { /* ignore */ }
            return false;
        }
        try
        {
            using (var key = Registry.CurrentUser.OpenSubKey(KeyPath, writable: true))
            {
                if (key != null)
                {
                    key.SetValue("ProxyEnable", backup.ProxyEnable ? 1 : 0, RegistryValueKind.DWord);
                    if (string.IsNullOrEmpty(backup.ProxyServer)) key.DeleteValue("ProxyServer", throwOnMissingValue: false);
                    else key.SetValue("ProxyServer", backup.ProxyServer, RegistryValueKind.String);
                    if (string.IsNullOrEmpty(backup.ProxyOverride)) key.DeleteValue("ProxyOverride", throwOnMissingValue: false);
                    else key.SetValue("ProxyOverride", backup.ProxyOverride, RegistryValueKind.String);
                    if (backup.HadAutoConfigUrl) key.SetValue("AutoConfigURL", backup.AutoConfigUrl, RegistryValueKind.String);
                    else key.DeleteValue("AutoConfigURL", throwOnMissingValue: false);
                }
            }
            NotifyWinInet();
            try { File.Delete(BackupPath); } catch { /* ignore */ }
            logs.Local("info", "proxy", "Windows system proxy settings restored");
            return true;
        }
        catch (Exception ex)
        {
            logs.Local("warn", "proxy", $"could not restore Windows system proxy: {ex.Message}");
            return false;
        }
    }

    /// <summary>Called on startup; restores leftover settings from an unclean shutdown.</summary>
    public void RecoverIfNeeded(LogStore logs)
    {
        if (!HasBackup) return;
        if (ReadBackup() == null)
        {
            logs.Local("warn", "proxy", "proxy_backup.json is unreadable; discarding the stale backup so the next connection records fresh settings");
            try { File.Delete(BackupPath); } catch { /* ignore */ }
            return;
        }
        logs.Local("warn", "proxy", "found a saved proxy backup from a previous session; restoring system proxy settings");
        Restore(logs);
    }

    public (bool Enabled, string Server) Current()
    {
        try
        {
            using var key = Registry.CurrentUser.OpenSubKey(KeyPath, writable: false);
            if (key == null) return (false, "");
            var enabled = Convert.ToInt32(key.GetValue("ProxyEnable", 0)) != 0;
            return (enabled, ReadString(key, "ProxyServer") ?? "");
        }
        catch
        {
            return (false, "");
        }
    }
}
