using System.Windows;
using System.Windows.Controls;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class DiagnosticsView : UserControl
{
    public DiagnosticsView()
    {
        InitializeComponent();
    }

    private async void Run_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm)
            await vm.RunPingAsync(vm.DiagnosticsTarget);
    }

    private async void RecoverClone_Click(object sender, RoutedEventArgs e)
    {
        if (DataContext is MainViewModel vm && sender is FrameworkElement { Tag: string id })
            await vm.RecoverCloneAsync(id);
    }
}
