using System.Windows;
using System.Windows.Controls;
using MultDnstt.Dialogs;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class SettingsView : UserControl
{
    public SettingsView()
    {
        InitializeComponent();
    }

    private MainViewModel Vm => (MainViewModel)DataContext;

    private async void ApplyDns_Click(object sender, RoutedEventArgs e) => await Vm.SettingsVm.ApplyDnsAsync();

    private async void ApplyTransport_Click(object sender, RoutedEventArgs e) => await Vm.SettingsVm.ApplyTransportAsync();

    private async void ApplyHotshare_Click(object sender, RoutedEventArgs e) => await Vm.SettingsVm.ApplyHotshareAsync();

    private void Discard_Click(object sender, RoutedEventArgs e) => Vm.SettingsVm.Discard();

    private async void Restore_Click(object sender, RoutedEventArgs e)
    {
        if (!ConfirmDialog.Show("Restore default settings?",
                "All preferences return to defaults. Profiles, resolvers and tunnels are preserved.",
                "Restore", danger: false)) return;
        Vm.Navigate("dashboard");
        await Vm.RestoreDefaultsAsync();
    }

    private void Export_Click(object sender, RoutedEventArgs e)
    {
        var profiles = Vm.State.Profiles.ToList();
        if (profiles.Count == 0) return;
        new ProfileExportDialog($"Export {profiles.Count} profiles", Vm.ExportProfilesJson(profiles), Vm.ExportProfilesShareString(profiles)).ShowDialog();
    }

    private void Import_Click(object sender, RoutedEventArgs e)
    {
        var dialog = new ImportDialog();
        dialog.ShowDialog();
        if (!string.IsNullOrWhiteSpace(dialog.Raw)) _ = Vm.ImportProfilesAsync(dialog.Raw);
    }

    private async void ResetTraffic_Click(object sender, RoutedEventArgs e) => await Vm.ResetTrafficStatsAsync();

    private void LiveLogs_Click(object sender, RoutedEventArgs e) => Vm.Navigate("logs");
}
