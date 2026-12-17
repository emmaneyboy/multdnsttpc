using System.Diagnostics;
using System.Net;
using System.Net.NetworkInformation;
using System.Net.Sockets;

namespace MultDnstt.Services;

public sealed record HotshareAddress(string Ip, string InterfaceName, string InterfaceDescription, bool IsPreferred);

/// <summary>
/// Hotshare helpers: LAN IPv4 discovery (excluding Wintun/multdnstt adapters),
/// proxy URL construction with URI-escaped credentials, and the optional
/// Windows Firewall inbound rule for the shared ports.
/// </summary>
public static class HotshareService
{
    public const string FirewallRuleName = "multdnstt Hotshare";

    public static List<HotshareAddress> DetectLanAddresses()
    {
        var defaultIndex = 0;
        try { defaultIndex = ConnectionManager.FindPhysicalDefaultInterfaceIndex(); } catch { /* ignore */ }

        var best = new Dictionary<string, (string Ip, string Name, string Description, int Rank)>(StringComparer.OrdinalIgnoreCase);
        try
        {
            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                if (!IsUsableAdapter(nic)) continue;
                IPInterfaceProperties props;
                try { props = nic.GetIPProperties(); } catch { continue; }
                var ifIndex = 0;
                try { ifIndex = props.GetIPv4Properties()?.Index ?? 0; } catch { /* ignore */ }
                var hasGateway = false;
                try
                {
                    hasGateway = props.GatewayAddresses.Any(g =>
                        g.Address.AddressFamily == AddressFamily.InterNetwork && !g.Address.Equals(IPAddress.Any));
                }
                catch { /* ignore */ }

                var rank = 50;
                if (ifIndex > 0 && ifIndex == defaultIndex) rank = 0;
                else if (hasGateway) rank = 10;
                else if (nic.NetworkInterfaceType is NetworkInterfaceType.Wireless80211 or NetworkInterfaceType.Ethernet) rank = 20;
                if (!hasGateway) rank += 5;
                if (nic.NetworkInterfaceType == NetworkInterfaceType.Wireless80211) rank -= 1;

                foreach (var ua in props.UnicastAddresses)
                {
                    var ip = ua.Address;
                    if (ip.AddressFamily != AddressFamily.InterNetwork) continue;
                    if (IPAddress.IsLoopback(ip) || ip.Equals(IPAddress.Any) || ip.Equals(IPAddress.Broadcast)) continue;
                    if (ip.ToString().StartsWith("169.254.", StringComparison.Ordinal)) continue; // link-local / APIPA
                    var itemRank = rank;
                    if (IsPrivateIPv4(ip)) itemRank -= 2;
                    var text = ip.ToString();
                    if (!best.TryGetValue(text, out var existing) || itemRank < existing.Rank)
                        best[text] = (text, nic.Name, nic.Description, itemRank);
                }
            }
        }
        catch
        {
            // Enumeration failure must never crash the UI; treat as no LAN IP.
        }

        return best.Values
            .OrderBy(v => v.Rank)
            .ThenBy(v => v.Ip, StringComparer.Ordinal)
            .Select((v, index) => new HotshareAddress(v.Ip, v.Name, v.Description, index == 0))
            .ToList();
    }

    private static bool IsUsableAdapter(NetworkInterface nic)
    {
        if (nic.OperationalStatus != OperationalStatus.Up) return false;
        if (nic.NetworkInterfaceType is NetworkInterfaceType.Loopback or NetworkInterfaceType.Tunnel) return false;
        if (nic.Name.StartsWith("multdnstt", StringComparison.OrdinalIgnoreCase)) return false;
        if ((nic.Description ?? "").Contains("Wintun", StringComparison.OrdinalIgnoreCase)) return false;
        if ((nic.Name ?? "").Contains("Wintun", StringComparison.OrdinalIgnoreCase)) return false;
        return true;
    }

    private static bool IsPrivateIPv4(IPAddress ip)
    {
        var b = ip.GetAddressBytes();
        if (b.Length != 4) return false;
        return b[0] == 10 ||
               (b[0] == 172 && b[1] >= 16 && b[1] <= 31) ||
               (b[0] == 192 && b[1] == 168);
    }

    public static string BuildSocksUrl(string ip, int port, bool auth, string username, string password) =>
        $"socks5://{AuthPrefix(auth, username, password)}{HostForUrl(ip)}:{port}";

    public static string BuildHttpUrl(string ip, int port, bool auth, string username, string password) =>
        $"http://{AuthPrefix(auth, username, password)}{HostForUrl(ip)}:{port}";

    private static string HostForUrl(string ip) => ip.Contains(':') ? $"[{ip}]" : ip;

    private static string AuthPrefix(bool auth, string username, string password)
    {
        if (!auth) return "";
        return $"{Uri.EscapeDataString(username ?? "")}:{Uri.EscapeDataString(password ?? "")}@";
    }

    // ------------------------------------------------------------------
    // Optional Windows Firewall inbound rule (app already runs elevated).
    // ------------------------------------------------------------------

    public static bool EnsureFirewallRule(IEnumerable<int> ports, LogStore logs)
    {
        var list = ports.Where(p => p >= 1 && p <= 65535).Distinct().OrderBy(p => p).ToList();
        if (list.Count == 0) return false;
        // Delete any previous rule with our name first so port changes do not
        // accumulate duplicate rules.
        RunNetsh($"advfirewall firewall delete rule name=\"{FirewallRuleName}\"", 6000);
        var portText = string.Join(",", list);
        var (ok, output) = RunNetsh(
            $"advfirewall firewall add rule name=\"{FirewallRuleName}\" dir=in action=allow protocol=TCP localport={portText} profile=any",
            8000);
        if (ok)
        {
            logs.Local("info", "hotshare", $"Windows Firewall inbound rule added for TCP {portText}");
            return true;
        }
        logs.Local("warn", "hotshare", "could not add Windows Firewall rule: " + output);
        return false;
    }

    public static void RemoveFirewallRule(LogStore logs)
    {
        var (ok, output) = RunNetsh($"advfirewall firewall delete rule name=\"{FirewallRuleName}\"", 6000);
        if (ok)
            logs.Local("info", "hotshare", "Windows Firewall inbound rule removed");
        else
            logs.Local("debug", "hotshare", "Windows Firewall rule cleanup: " + output);
    }

    private static (bool Ok, string Output) RunNetsh(string arguments, int timeoutMs)
    {
        try
        {
            var psi = new ProcessStartInfo
            {
                FileName = "netsh",
                Arguments = arguments,
                UseShellExecute = false,
                CreateNoWindow = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true,
            };
            using var proc = Process.Start(psi);
            if (proc == null) return (false, "netsh could not start");
            var stdout = proc.StandardOutput.ReadToEnd();
            var stderr = proc.StandardError.ReadToEnd();
            if (!proc.WaitForExit(timeoutMs))
            {
                try { proc.Kill(entireProcessTree: true); } catch { /* ignore */ }
                return (false, "netsh timed out");
            }
            var text = string.Join(" ", new[] { stdout, stderr }.Where(s => !string.IsNullOrWhiteSpace(s))).Trim();
            return (proc.ExitCode == 0, text.Length == 0 ? $"exit code {proc.ExitCode}" : text);
        }
        catch (Exception ex)
        {
            return (false, ex.Message);
        }
    }
}
