using System.Drawing;
using System.Runtime.InteropServices;
using System.Windows;
using Forms = System.Windows.Forms;

namespace MultDnstt.Services;

/// <summary>
/// Windows replacement for the Android foreground notification: a tray icon
/// with live state/rates in its tooltip and context actions (open, connect /
/// disconnect, reconnect, quit).
/// </summary>
public sealed class TrayService : IDisposable
{
    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool DestroyIcon(IntPtr hIcon);

    private readonly Forms.NotifyIcon _icon;
    private readonly Forms.ToolStripMenuItem _toggleItem;
    private readonly Forms.ToolStripMenuItem _reconnectItem;
    private Icon? _ownedIcon;

    public event Action? ShowRequested;
    public event Action? MiniRequested;
    public event Action? ToggleRequested;
    public event Action? ReconnectRequested;
    public event Action? QuitRequested;

    public TrayService()
    {
        _toggleItem = new Forms.ToolStripMenuItem("Connect", null, (_, _) => ToggleRequested?.Invoke());
        _reconnectItem = new Forms.ToolStripMenuItem("Reconnect", null, (_, _) => ReconnectRequested?.Invoke());
        var openItem = new Forms.ToolStripMenuItem("Open multdnstt", null, (_, _) => ShowRequested?.Invoke());
        var miniItem = new Forms.ToolStripMenuItem("Mini window", null, (_, _) => MiniRequested?.Invoke());
        var quitItem = new Forms.ToolStripMenuItem("Quit", null, (_, _) => QuitRequested?.Invoke());
        var menu = new Forms.ContextMenuStrip();
        menu.Items.Add(openItem);
        menu.Items.Add(miniItem);
        menu.Items.Add(new Forms.ToolStripSeparator());
        menu.Items.Add(_toggleItem);
        menu.Items.Add(_reconnectItem);
        menu.Items.Add(new Forms.ToolStripSeparator());
        menu.Items.Add(quitItem);

        _ownedIcon = CreateTrayIcon();
        _icon = new Forms.NotifyIcon
        {
            Icon = _ownedIcon,
            Text = "multdnstt — disconnected",
            Visible = true,
            ContextMenuStrip = menu,
        };
        _icon.MouseClick += (_, e) =>
        {
            if (e.Button != Forms.MouseButtons.Left) return;
            if (e.Clicks >= 2) ShowRequested?.Invoke();
            else MiniRequested?.Invoke();
        };
    }

    public void Update(string status, string tooltip, bool active, bool canReconnect)
    {
        try
        {
            _icon.Text = tooltip.Length > 127 ? tooltip[..127] : tooltip;
            _toggleItem.Text = active ? "Disconnect" : "Connect";
            _reconnectItem.Enabled = canReconnect;
        }
        catch
        {
            // NotifyIcon text can throw during shutdown.
        }
    }

    public void ShowBalloon(string title, string text, bool warning = false)
    {
        try
        {
            _icon.ShowBalloonTip(3500, title, text, warning ? Forms.ToolTipIcon.Warning : Forms.ToolTipIcon.Info);
        }
        catch
        {
            // ignore
        }
    }

    private static Icon CreateTrayIcon()
    {
        try
        {
            var resource = Application.GetResourceStream(new Uri("pack://application:,,,/Assets/app.ico"));
            if (resource?.Stream != null)
            {
                using var stream = resource.Stream;
                return new Icon(stream, Forms.SystemInformation.SmallIconSize);
            }
        }
        catch
        {
            // Fall back to the drawn icon below.
        }
        using var bmp = new Bitmap(32, 32);
        using (var g = Graphics.FromImage(bmp))
        {
            g.SmoothingMode = System.Drawing.Drawing2D.SmoothingMode.AntiAlias;
            g.Clear(Color.Transparent);
            using var bg = new SolidBrush(Color.FromArgb(0, 150, 136));
            using var shield = new System.Drawing.Drawing2D.GraphicsPath();
            var pts = new[]
            {
                new PointF(16, 2), new PointF(28, 6), new PointF(28, 16),
                new PointF(24, 24), new PointF(16, 30), new PointF(8, 24),
                new PointF(4, 16), new PointF(4, 6),
            };
            shield.AddPolygon(pts);
            g.FillPath(bg, shield);
            using var font = new System.Drawing.Font("Segoe UI", 14f, System.Drawing.FontStyle.Bold, GraphicsUnit.Pixel);
            using var fg = new SolidBrush(Color.White);
            var sf = new StringFormat { Alignment = StringAlignment.Center, LineAlignment = StringAlignment.Center };
            g.DrawString("M", font, fg, new RectangleF(0, 1, 32, 30), sf);
        }
        var hIcon = bmp.GetHicon();
        try
        {
            using var temp = Icon.FromHandle(hIcon);
            return (Icon)temp.Clone();
        }
        finally
        {
            DestroyIcon(hIcon);
        }
    }

    public void Dispose()
    {
        try
        {
            _icon.Visible = false;
            _icon.Dispose();
        }
        catch
        {
            // ignore
        }
        try { _ownedIcon?.Dispose(); } catch { /* ignore */ }
        _ownedIcon = null;
    }
}
