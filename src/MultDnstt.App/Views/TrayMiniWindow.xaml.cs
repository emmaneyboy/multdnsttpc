using System.Windows;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class TrayMiniWindow : Window
{
    public TrayMiniWindow(MainViewModel vm)
    {
        InitializeComponent();
        DataContext = vm;
    }

    public void ShowNearTray()
    {
        if (!IsVisible) Show();
        UpdateLayout();
        var area = SystemParameters.WorkArea;
        Left = Math.Max(area.Left + 8, area.Right - ActualWidth - 12);
        Top = Math.Max(area.Top + 8, area.Bottom - ActualHeight - 12);
        Activate();
    }

    private void Window_Deactivated(object? sender, EventArgs e)
    {
        if (IsVisible) Hide();
    }

    private void Connect_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm) _ = vm.ToggleVpnAsync();
    }

    private void Reconnect_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm) _ = vm.ReconnectAsync();
    }

    private void Open_Click(object sender, RoutedEventArgs e)
    {
        Hide();
        if (Application.Current.MainWindow is MainWindow main) main.RestoreFromTray();
    }
}
