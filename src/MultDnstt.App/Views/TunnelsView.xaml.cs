using System.Windows;
using System.Windows.Controls;
using MultDnstt.Dialogs;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class TunnelsView : UserControl
{
    public TunnelsView()
    {
        InitializeComponent();
    }

    private MainViewModel Vm => (MainViewModel)DataContext;

    private async void AddFromActive_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string tag } && int.TryParse(tag, out var count))
            await Vm.AddClonesFromActiveAsync(count);
    }

    private void Spawn_Click(object sender, RoutedEventArgs e)
    {
        if (Vm.State.Profiles.Count == 0)
        {
            Vm.ShowMessage("Create a profile first");
            Vm.Navigate("profiles");
            return;
        }
        ShowAddDialog();
    }

    private void SpawnOrCreate_Click(object sender, RoutedEventArgs e)
    {
        if (Vm.State.Profiles.Count == 0)
        {
            Vm.Navigate("profiles");
            return;
        }
        ShowAddDialog();
    }

    private void ShowAddDialog()
    {
        var dialog = new AddCloneDialog(Vm.State.Profiles, Vm.State.ActiveProfileId);
        dialog.ShowDialog();
        if (dialog.Confirmed)
        {
            _ = Vm.AddClonesAsync(dialog.ProfileId, dialog.Count);
        }
    }

    private async void PingAll_Click(object sender, RoutedEventArgs e)
    {
        await Vm.RunPingAsync();
    }

    private async void Clear_Click(object sender, RoutedEventArgs e)
    {
        if (Vm.State.Clones.Count == 0) return;
        var dialog = new ClearClonesDialog(Vm.State.Clones.ToList(), Vm.State.Profiles.ToList());
        dialog.ShowDialog();
        if (dialog.Confirmed)
            await Vm.DeleteClonesForProfileAsync(dialog.ProfileFilter);
    }

    private async void Toggle_Click(object sender, RoutedEventArgs e)
    {
        if (sender is CheckBox { Tag: string id } box)
            await Vm.SetCloneEnabledAsync(id, box.IsChecked == true);
    }

    private void Edit_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string id }) return;
        var spec = Vm.State.Clones.FirstOrDefault(c => c.Id == id);
        if (spec == null) return;
        var dialog = new CloneDialog(spec, Vm.State.Profiles.ToList(), Vm.State.Resolvers.ToList());
        dialog.ShowDialog();
        if (dialog.Result != null) _ = Vm.UpdateCloneAsync(dialog.Result);
    }

    private async void Duplicate_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string id })
            await Vm.DuplicateCloneAsync(id);
    }

    private async void Delete_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string id }) return;
        var spec = Vm.State.Clones.FirstOrDefault(c => c.Id == id);
        if (spec == null) return;
        if (ConfirmDialog.Show("Delete tunnel?",
                $"\u201c{spec.Name}\u201d will be removed. Other tunnels and their active sessions are not affected.",
                "Delete", danger: true))
        {
            await Vm.DeleteCloneAsync(id);
        }
    }

    private async void Shuffle_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string id })
            await Vm.ReshuffleCloneResolverAsync(id);
    }

    private async void Recover_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string id })
            await Vm.RecoverCloneAsync(id);
    }
}
