using System.Windows;
using System.Windows.Controls;
using MultDnstt.Dialogs;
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

    private async void RecentLink_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string link } && DataContext is MainViewModel vm)
            await vm.ConnectLinkAsync(link);
    }

    private async void RemoveRecentLink_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string link } && DataContext is MainViewModel vm)
            await vm.RemoveRecentLinkAsync(link);
    }

    private async void ClearRecent_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm) await vm.ClearRecentLinksAsync();
    }

    private async void CreateProfile_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is not MainViewModel vm) return;
        var dialog = new ProfileDialog(null, vm.State.Resolvers.ToList());
        dialog.ShowDialog();
        if (dialog.Result != null) await vm.SaveProfileAsync(dialog.Result);
    }

    private async void TestProfile_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm) await vm.TestActiveProfileAsync();
    }

    private void OpenShare_Click(object sender, RoutedEventArgs e) => Vm.Navigate("share");

    private async void Reconnect_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm) await vm.ReconnectAsync();
    }

    private void Diagnostics_Click(object sender, RoutedEventArgs e) => Vm.Navigate("diagnostics");
    private void Logs_Click(object sender, RoutedEventArgs e) => Vm.Navigate("logs");
    private void Profiles_Click(object sender, RoutedEventArgs e) => Vm.Navigate("profiles");
    private void Settings_Click(object sender, RoutedEventArgs e) => Vm.Navigate("settings");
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
}
