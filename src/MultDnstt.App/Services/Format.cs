using System.Globalization;

namespace MultDnstt.Services;

public static class Fmt
{
    public static string Bytes(long bytes)
    {
        if (bytes < 0) return "0 B";
        if (bytes < 1024) return $"{bytes} B";
        var units = new[] { "KB", "MB", "GB", "TB" };
        double value = bytes;
        var unit = -1;
        while (value >= 1024 && unit < units.Length - 1)
        {
            value /= 1024;
            unit++;
        }
        return string.Format(CultureInfo.InvariantCulture, "{0:0.0} {1}", value, units[unit]);
    }

    public static string Bytes(double bytes) => Bytes((long)Math.Max(0, bytes));

    public static string Rate(double bytesPerSecond)
    {
        if (bytesPerSecond <= 0) return "0 B/s";
        return Bytes((long)bytesPerSecond) + "/s";
    }

    public static string Duration(long millis)
    {
        if (millis <= 0) return "—";
        var totalSeconds = millis / 1000;
        var h = totalSeconds / 3600;
        var m = (totalSeconds % 3600) / 60;
        var s = totalSeconds % 60;
        if (h > 0) return $"{h}h {m:00}m {s:00}s";
        if (m > 0) return $"{m}m {s:00}s";
        return $"{s}s";
    }

    public static string Rtt(long ms) => ms <= 0 ? "—" : $"{ms} ms";

    public static string Count(long value) => value.ToString("N0", CultureInfo.InvariantCulture);

    public static string MaskSecret(string value, bool revealed)
    {
        if (string.IsNullOrEmpty(value)) return "—";
        if (revealed) return value;
        return value.Length <= 8 ? "••••••••" : value[..4] + "••••••••" + value[^2..];
    }

    public static string StateLabel(string state) => state switch
    {
        "healthy" => "Healthy",
        "degraded" => "Degraded",
        "reconnecting" => "Reconnecting",
        "quarantined" => "Quarantined",
        "connecting" => "Connecting",
        "disabled" => "Disabled",
        "stopped" => "Stopped",
        "" => "Stopped",
        _ => char.ToUpperInvariant(state[0]) + state[1..],
    };

    public static string LogTime(long unixMs)
    {
        var local = DateTimeOffset.FromUnixTimeMilliseconds(unixMs).ToLocalTime();
        return local.ToString("HH:mm:ss.fff", CultureInfo.InvariantCulture);
    }
}
