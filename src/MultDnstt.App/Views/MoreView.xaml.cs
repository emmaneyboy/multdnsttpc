using System.Windows;
using System.Windows.Controls;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class MoreView : UserControl
{
    public MoreView()
    {
        InitializeComponent();
    }

    private void Navigate_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: string page } && DataContext is MainViewModel vm)
            vm.Navigate(page);
    }
}
