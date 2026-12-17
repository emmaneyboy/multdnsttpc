namespace MultDnstt.Services;

/// <summary>A remote SOCKS5 endpoint parsed from a shared <c>socks5://</c> link.</summary>
public sealed record RemoteProxy(string Host, int Port, string Username = "", string Password = "")
{
    public bool HasAuth => Username.Length > 0 || Password.Length > 0;
}

/// <summary>
/// Parses links produced by Hotshare, e.g. <c>socks5://user:p%40ss@192.168.43.1:10808</c>.
/// Only SOCKS5 is accepted (TCP + UDP); HTTP links cannot carry UDP.
/// </summary>
public static class ProxyLink
{
    public static bool TryParse(string? raw, out RemoteProxy? proxy, out string error)
    {
        proxy = null;
        error = "";
        var text = (raw ?? "").Trim();
        if (text.Length == 0) { error = "Paste a socks5:// link first"; return false; }

        var schemeEnd = text.IndexOf("://", StringComparison.Ordinal);
        if (schemeEnd <= 0) { error = "Link must look like socks5://host:port"; return false; }
        var scheme = text[..schemeEnd].ToLowerInvariant();
        if (scheme is "http" or "https")
        {
            error = "HTTP links can't carry UDP. Ask the sharing device for its socks5:// link";
            return false;
        }
        if (scheme is not ("socks5" or "socks5h" or "socks"))
        {
            error = $"Unsupported link type \"{scheme}\" - use socks5://";
            return false;
        }

        var rest = text[(schemeEnd + 3)..];
        var cut = rest.IndexOfAny(new[] { '/', '?', '#' });
        if (cut >= 0) rest = rest[..cut];
        if (rest.Length == 0) { error = "Link has no host"; return false; }

        string user = "", pass = "";
        var at = rest.LastIndexOf('@');
        if (at >= 0)
        {
            var cred = rest[..at];
            rest = rest[(at + 1)..];
            var colon = cred.IndexOf(':');
            user = Decode(colon >= 0 ? cred[..colon] : cred);
            pass = Decode(colon >= 0 ? cred[(colon + 1)..] : "");
            if (System.Text.Encoding.UTF8.GetByteCount(user) > 255 || System.Text.Encoding.UTF8.GetByteCount(pass) > 255)
            {
                error = "Username and password must be 255 bytes or shorter";
                return false;
            }
        }

        string host;
        string? portText;
        if (rest.StartsWith('['))
        {
            var close = rest.IndexOf(']');
            if (close < 0) { error = "Malformed IPv6 address"; return false; }
            host = rest[1..close];
            var after = rest[(close + 1)..];
            portText = after.StartsWith(':') ? after[1..] : null;
        }
        else
        {
            var colon = rest.LastIndexOf(':');
            if (colon >= 0) { host = rest[..colon]; portText = rest[(colon + 1)..]; }
            else { host = rest; portText = null; }
        }
        if (string.IsNullOrWhiteSpace(host) || host.Any(char.IsWhiteSpace)) { error = "Invalid host in link"; return false; }
        if (!int.TryParse(string.IsNullOrEmpty(portText) ? "1080" : portText, out var port) || port is < 1 or > 65535)
        {
            error = "Invalid port in link";
            return false;
        }
        proxy = new RemoteProxy(host, port, user, pass);
        return true;
    }

    private static string Decode(string value)
    {
        try { return Uri.UnescapeDataString(value); }
        catch { return value; }
    }
}
