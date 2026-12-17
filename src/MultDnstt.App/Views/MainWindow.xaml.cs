using System.ComponentModel;
using System.Windows;
using System.Windows.Threading;
using MultDnstt.Dialogs;
using MultDnstt.Services;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class MainWindow : Window
{
    private readonly MainViewModel _vm;
    private readonly TrayService _tray;
    private readonly DispatcherTimer _toastTimer;
    private bool _forceClose;
    private bool _trayHintShown;

    public MainWindow(MainViewModel vm, TrayService tray)
    {
        InitializeComponent();
        _vm = vm;
        _tray = tray;
        DataContext = vm;

        // Fit smaller displays (e.g. 1366x768 laptops) inside the work area.
        var workArea = SystemParameters.WorkArea;
        if (Width > workArea.Width) Width = workArea.Width;
        if (Height > workArea.Height) Height = workArea.Height;
        MaxWidth = workArea.Width;
        MaxHeight = workArea.Height;

        _toastTimer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(3.4) };
        _toastTimer.Tick += (_, _) =>
        {
            _toastTimer.Stop();
            ToastBorder.Visibility = Visibility.Collapsed;
        };

    }

    private void Window_SourceInitialized(object? sender, EventArgs e)
    {
        ThemeManager.ApplyTitleBar(this);
    }

    public void ShowToast(string text)
    {
        ToastText.Text = text;
        ToastBorder.Visibility = Visibility.Visible;
        _toastTimer.Stop();
        _toastTimer.Start();
    }

    private async void Connect_Click(object sender, RoutedEventArgs e)
    {
        await _vm.ToggleVpnAsync();
    }

    private async void Reconnect_Click(object sender, RoutedEventArgs e)
    {
        await _vm.ReconnectAsync();
    }

    private void Back_Click(object sender, RoutedEventArgs e)
    {
        _vm.GoBack();
    }

    private void OpenLogs_Click(object sender, RoutedEventArgs e)
    {
        _vm.Navigate("logs");
    }

    private void RestartAdmin_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            WindowsElevation.StartElevated(autoConnect: _vm.IsVpnActive);
            QuitFromTray();
        }
        catch (Exception ex)
        {
            _vm.ShowMessage("Could not restart as administrator: " + ex.Message);
        }
    }

    public void RestoreFromTray()
    {
        Show();
        if (WindowState == WindowState.Minimized) WindowState = WindowState.Normal;
        Activate();
        Topmost = true;
        Topmost = false;
        Focus();
    }

    /// <summary>Quit path used by the tray menu and the exit prompt.</summary>
    public void QuitFromTray()
    {
        _forceClose = true;
        Hide();
        Application.Current.Shutdown();
    }

    private void Window_Closing(object? sender, CancelEventArgs e)
    {
        if (_forceClose) return;
        e.Cancel = true;

        if (!_vm.Settings.CloseToTray)
        {
            QuitFromTray();
            return;
        }

        var dialog = new ExitPromptDialog(_vm) { Owner = this };
        dialog.ShowDialog();
        switch (dialog.Choice)
        {
            case ExitChoice.Minimize:
                Hide();
                if (!_trayHintShown)
                {
                    _trayHintShown = true;
                    _tray.ShowBalloon("multdnstt is still running",
                        _vm.IsVpnActive
                            ? "The tunnel stays active in the tray. Double-click the tray icon to reopen."
                            : "Double-click the tray icon to reopen multdnstt, or use its menu to quit.");
                }
                break;
            case ExitChoice.Quit:
                QuitFromTray();
                break;
        }
    }
}
