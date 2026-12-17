using System.Windows;
using System.Windows.Controls;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class DashboardView : UserControl
{
    public DashboardView()
    {
        InitializeComponent();
    }

    private MainViewModel Vm => (MainViewModel)DataContext;

    private async void Connect_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm) await vm.ToggleVpnAsync();
    }

    private async void ConnectLink_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm) await vm.ConnectLinkAsync(LinkBox.Text);
    }

    private async void Reconnect_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm) await vm.ReconnectAsync();
    }

    private void Diagnostics_Click(object sender, RoutedEventArgs e) => Vm.Navigate("diagnostics");
    private void Logs_Click(object sender, RoutedEventArgs e) => Vm.Navigate("logs");
    private void Profiles_Click(object sender, RoutedEventArgs e) => Vm.Navigate("profiles");
    private void Settings_Click(object sender, RoutedEventArgs e) => Vm.Navigate("settings");
    private void CreateProfile_Click(object sender, RoutedEventArgs e) => Vm.Navigate("profiles");
    private void ManageClones_Click(object sender, RoutedEventArgs e) => Vm.Navigate("tunnels");

    private async void Reset_Click(object sender, RoutedEventArgs e)
    {
        await Vm.ResetTrafficStatsAsync();
    }

    private async void AddClones_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string tag } && int.TryParse(tag, out var count))
            await Vm.AddClonesFromActiveAsync(count);
    }

    private void CopySocks_Click(object sender, RoutedEventArgs e) => CopyUrl(Vm.HotshareSocksUrl, "SOCKS5 URL");

    private void CopyHttp_Click(object sender, RoutedEventArgs e) => CopyUrl(Vm.HotshareHttpUrl, "HTTP proxy URL");

    private void CopyUrl(string url, string label)
    {
        if (string.IsNullOrWhiteSpace(url)) return;
        try
        {
            Clipboard.SetText(url);
            Vm.ShowMessage(label + " copied");
        }
        catch
        {
            Vm.ShowMessage("Could not copy to clipboard");
        }
    }
}
