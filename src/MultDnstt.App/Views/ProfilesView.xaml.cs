using System.Windows;
using System.Windows.Controls;
using MultDnstt.Dialogs;
using MultDnstt.Models;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class ProfilesView : UserControl
{
    public ProfilesView()
    {
        InitializeComponent();
    }

    private MainViewModel Vm => (MainViewModel)DataContext;

    private void New_Click(object sender, RoutedEventArgs e)
    {
        var dialog = new ProfileDialog(null, Vm.State.Resolvers.ToList());
        dialog.ShowDialog();
        if (dialog.Result != null) _ = Vm.SaveProfileAsync(dialog.Result);
    }

    private void Edit_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string id }) return;
        var profile = Vm.State.Profiles.FirstOrDefault(p => p.Id == id);
        if (profile == null) return;
        var dialog = new ProfileDialog(profile, Vm.State.Resolvers.ToList());
        dialog.ShowDialog();
        if (dialog.Result != null) _ = Vm.SaveProfileAsync(dialog.Result);
    }

    private void Reveal_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string id })
            Vm.ToggleProfileReveal(id);
    }

    private async void Activate_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string id })
            await Vm.SetActiveProfileAsync(id);
    }

    private async void Spawn_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string tag }) return;
        var parts = tag.Split('|');
        if (parts.Length == 2 && int.TryParse(parts[1], out var count))
            await Vm.AddClonesAsync(parts[0], count);
    }

    private async void Duplicate_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string id })
            await Vm.DuplicateProfileAsync(id);
    }

    private async void Delete_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string id }) return;
        var profile = Vm.State.Profiles.FirstOrDefault(p => p.Id == id);
        if (profile == null) return;
        if (ConfirmDialog.Show("Delete profile?",
                $"\u201c{profile.Name}\u201d and every tunnel created from it will be removed. Other tunnels keep running.",
                "Delete", danger: true))
        {
            await Vm.DeleteProfileAsync(id);
        }
    }

    private void Import_Click(object sender, RoutedEventArgs e)
    {
        var dialog = new ImportDialog();
        dialog.ShowDialog();
        if (!string.IsNullOrWhiteSpace(dialog.Raw)) _ = Vm.ImportProfilesAsync(dialog.Raw);
    }

    private void ExportAll_Click(object sender, RoutedEventArgs e)
    {
        var profiles = Vm.State.Profiles.ToList();
        if (profiles.Count == 0) return;
        var json = Vm.ExportProfilesJson(profiles);
        var share = Vm.ExportProfilesShareString(profiles);
        var title = profiles.Count == 1 ? "Export profile" : $"Export {profiles.Count} profiles";
        new ProfileExportDialog(title, json, share).ShowDialog();
    }

    private void ExportOne_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string id }) return;
        var profile = Vm.State.Profiles.FirstOrDefault(p => p.Id == id);
        if (profile == null) return;
        var list = new List<Profile> { profile };
        var json = Vm.ExportProfilesJson(list);
        var share = Vm.ExportProfilesShareString(list);
        new ProfileExportDialog("Export profile", json, share).ShowDialog();
    }
}
