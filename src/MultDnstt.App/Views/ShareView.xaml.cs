using System.Windows;
using System.Windows.Controls;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class ShareView : UserControl
{
    public ShareView()
    {
        InitializeComponent();
    }

    private MainViewModel Vm => (MainViewModel)DataContext;

    private void CopySocks_Click(object sender, RoutedEventArgs e) => CopyUrl(Vm.HotshareSocksUrl, "SOCKS5 URL");

    private void CopyHttp_Click(object sender, RoutedEventArgs e) => CopyUrl(Vm.HotshareHttpUrl, "HTTP proxy URL");

    private void CopySelected_Click(object sender, RoutedEventArgs e) => CopyUrl(Vm.HotsharePrimaryUrl, "Share URL");

    private async void ApplyHotshare_Click(object sender, RoutedEventArgs e) => await Vm.SettingsVm.ApplyHotshareAsync();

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
