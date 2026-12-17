using System.IO;
using System.Threading;
using System.Windows;
using System.Windows.Threading;
using MultDnstt.Services;
using MultDnstt.ViewModels;
using MultDnstt.Views;

namespace MultDnstt;

public partial class App : Application
{
    private Mutex? _instanceMutex;
    private LogStore? _logs;
    private AppRepository? _repo;
    private SystemProxyService? _proxy;
    private EngineProcess? _engine;
    private ConnectionManager? _conn;
    private TelemetryService? _telemetry;
    private MainViewModel? _vm;
    private TrayService? _tray;
    private MainWindow? _window;
    private TrayMiniWindow? _miniWindow;
    private bool _autoConnect;
    private bool _startMinimized;

    protected override void OnStartup(StartupEventArgs e)
    {
        base.OnStartup(e);

        // Single-instance guard. An elevated relaunch (--autoconnect) waits for
        // the previous instance to release the mutex during shutdown.
        _instanceMutex = new Mutex(true, @"Local\MultDnstt.PC.SingleInstance", out var createdNew);
        if (!createdNew)
        {
            var acquired = false;
            try { acquired = _instanceMutex.WaitOne(15000); } catch (AbandonedMutexException) { acquired = true; }
            if (!acquired)
            {
                MessageBox.Show("multdnstt is already running.", "multdnstt", MessageBoxButton.OK, MessageBoxImage.Information);
                Shutdown();
                return;
            }
        }

        _autoConnect = e.Args.Any(a => string.Equals(a, "--autoconnect", StringComparison.OrdinalIgnoreCase));
        _startMinimized = e.Args.Any(a => string.Equals(a, "--minimized", StringComparison.OrdinalIgnoreCase));

        DispatcherUnhandledException += OnDispatcherUnhandledException;

        _logs = new LogStore();
        _repo = new AppRepository();
        _proxy = new SystemProxyService();
        _engine = new EngineProcess();
        _conn = new ConnectionManager(_engine, _proxy, _logs);
        _telemetry = new TelemetryService(_engine, _logs);
        _vm = new MainViewModel(_repo, _engine, _conn, _telemetry, _logs, _proxy);
        _tray = new TrayService();
        var tray = _tray;
        var vm = _vm;

        ThemeManager.Apply(_repo.State.Settings.ThemeMode);
        _logs.Local("info", "app", $"multdnstt {AppPaths.DisplayVersion} starting (elevated={_conn.IsElevated})");
        _proxy.RecoverIfNeeded(_logs);

        _engine.StderrLine += line =>
        {
            if (string.IsNullOrWhiteSpace(line)) return;
            if (line.StartsWith("multdnstt-engine", StringComparison.Ordinal)) return;
            _logs.Local("debug", "sidecar", line);
        };
        _engine.ProcessExited += code =>
        {
            if (_vm == null) return;
            Dispatcher.BeginInvoke(async () =>
            {
                try
                {
                    if (_conn == null) return;
                    _logs?.Local("warn", "engine", $"engine sidecar exited (code {code})");
                    if (_conn.State.Phase != VpnPhase.Disconnected)
                    {
                        await _conn.StopAsync();
                        vm.ShowMessage("Engine sidecar exited unexpectedly; tunnel stopped");
                    }
                }
                catch
                {
                    // ignore shutdown races
                }
            });
        };

        _window = new MainWindow(vm, tray);
        MainWindow = _window;
        var miniWindow = new TrayMiniWindow(vm);
        _miniWindow = miniWindow;
        _window.Loaded += async (_, _) =>
        {
            if (_autoConnect)
            {
                _logs.Local("info", "app", "auto-connecting after elevated relaunch");
                await vm.ToggleVpnAsync();
            }
        };

        vm.MessageShown += text => _window.ShowToast(text);
        vm.PropertyChanged += (_, _) => UpdateTray();
        _conn.StateChanged += state =>
        {
            Dispatcher.BeginInvoke(UpdateTray);
        };
        tray.ShowRequested += () => _window.RestoreFromTray();
        tray.MiniRequested += () => miniWindow.ShowNearTray();
        tray.ToggleRequested += async () => await vm.ToggleVpnAsync();
        tray.ReconnectRequested += async () => await vm.ReconnectAsync();
        tray.QuitRequested += () => _window.QuitFromTray();

        _telemetry.Start();
        UpdateTray();

        if (_startMinimized)
        {
            _window.ShowInTaskbar = false;
            _window.WindowState = WindowState.Minimized;
            _window.Show();
            _window.Hide();
        }
        else
        {
            _window.Show();
        }
    }

    private void UpdateTray()
    {
        if (_tray == null || _vm == null) return;
        var title = $"{_vm.SidebarStatusTitle} — {_vm.SidebarStatusDetail}";
        var tooltip = _vm.IsVpnConnected
            ? $"multdnstt — {_vm.VpnStatusTitle} · {_vm.SpeedReadoutText}"
            : $"multdnstt — {title}";
        _tray.Update(_vm.SidebarStatusTitle, tooltip, _vm.IsVpnActive, _vm.IsVpnActive || _vm.Vpn.Phase == VpnPhase.Error);
    }

    private void OnDispatcherUnhandledException(object sender, DispatcherUnhandledExceptionEventArgs e)
    {
        try
        {
            var text = $"[{DateTime.Now:O}] {e.Exception}\n\n";
            File.AppendAllText(AppPaths.CrashLogFile, text);
            _logs?.Local("error", "app", "unhandled UI exception: " + e.Exception.Message);
        }
        catch
        {
            // ignore
        }
        e.Handled = true;
        _vm?.ShowMessage("Unexpected error: " + e.Exception.Message);
    }

    protected override void OnExit(ExitEventArgs e)
    {
        try
        {
            if (_conn != null)
            {
                Task.Run(async () => await _conn.StopAsync()).Wait(9000);
            }
            if (_proxy != null && _proxy.HasBackup)
            {
                _proxy.Restore(_logs ?? new LogStore());
            }
            try { HotshareService.RemoveFirewallRule(_logs ?? new LogStore()); } catch { /* ignore */ }
            _vm?.Dispose();
            _telemetry?.Dispose();
            try { _miniWindow?.Close(); } catch { /* ignore */ }
            _tray?.Dispose();
            _engine?.Dispose();
        }
        catch
        {
            // never block exit
        }
        try
        {
            _instanceMutex?.ReleaseMutex();
            _instanceMutex?.Dispose();
        }
        catch
        {
            // ignore
        }
        base.OnExit(e);
    }
}
