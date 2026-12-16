using System.Windows;
using System.Windows.Controls;
using MultDnstt.Dialogs;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class ResolversView : UserControl
{
    public ResolversView()
    {
        InitializeComponent();
    }

    private MainViewModel Vm => (MainViewModel)DataContext;

    private void New_Click(object sender, RoutedEventArgs e)
    {
        var dialog = new ResolverDialog(null);
        dialog.ShowDialog();
        if (dialog.Result != null) _ = Vm.SaveResolverAsync(dialog.Result);
    }

    private void Edit_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string id }) return;
        var resolver = Vm.State.Resolvers.FirstOrDefault(r => r.Id == id);
        if (resolver == null) return;
        var dialog = new ResolverDialog(resolver);
        dialog.ShowDialog();
        if (dialog.Result != null) _ = Vm.SaveResolverAsync(dialog.Result);
    }

    private async void Toggle_Click(object sender, RoutedEventArgs e)
    {
        if (sender is CheckBox { Tag: string id } box)
            await Vm.SetResolverEnabledAsync(id, box.IsChecked == true);
    }

    private async void Delete_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string id }) return;
        var resolver = Vm.State.Resolvers.FirstOrDefault(r => r.Id == id);
        if (resolver == null) return;
        if (ConfirmDialog.Show("Delete resolver?",
                $"\u201c{resolver.Name}\u201d will be removed from every profile and tunnel assignment.",
                "Delete", danger: true))
        {
            await Vm.DeleteResolverAsync(id);
        }
    }

    private async void AddPreset_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string id }) return;
        var preset = Vm.AvailablePresets().FirstOrDefault(p => p.Id == id);
        if (preset != null) await Vm.AddPresetsAsync(new[] { preset });
    }
}
