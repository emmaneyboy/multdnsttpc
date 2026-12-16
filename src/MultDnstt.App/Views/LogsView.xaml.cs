using System.IO;
using System.Windows;
using System.Windows.Controls;
using Microsoft.Win32;
using MultDnstt.ViewModels;

namespace MultDnstt.Views;

public partial class LogsView : UserControl
{
    public LogsView()
    {
        InitializeComponent();
    }

    private MainViewModel Vm => (MainViewModel)DataContext;

    private void Pause_Click(object sender, RoutedEventArgs e) => Vm.ToggleLogsPaused();

    private void Copy_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            Clipboard.SetText(Vm.Logs.ExportText(Vm.LogLevelFilter, Vm.LogQuery));
            Vm.ShowMessage("Filtered logs copied to the clipboard");
        }
        catch
        {
            Vm.ShowMessage("Clipboard is busy; try again");
        }
    }

    private void Save_Click(object sender, RoutedEventArgs e)
    {
        var dialog = new SaveFileDialog
        {
            Title = "Export multdnstt logs",
            FileName = $"multdnstt-logs-{DateTime.Now:yyyyMMdd-HHmmss}.log",
            Filter = "Log files (*.log)|*.log|Text files (*.txt)|*.txt|All files (*.*)|*.*",
            DefaultExt = ".log",
        };
        if (dialog.ShowDialog() != true) return;
        try
        {
            File.WriteAllText(dialog.FileName, Vm.Logs.ExportText(Vm.LogLevelFilter, Vm.LogQuery));
            Vm.ShowMessage("Logs saved to " + dialog.FileName);
        }
        catch (Exception ex)
        {
            Vm.ShowMessage("Could not save logs: " + ex.Message);
        }
    }

    private void Clear_Click(object sender, RoutedEventArgs e) => Vm.ClearLogs();
}
