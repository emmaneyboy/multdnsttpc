using System.Windows;
using System.Windows.Controls;
using MultDnstt.Models;
using MultDnstt.ViewModels;

namespace MultDnstt.Dialogs;

public sealed class ConfirmDialog : DialogBase
{
    public bool Confirmed { get; private set; }

    public ConfirmDialog(string title, string text, string confirmLabel = "Confirm", bool danger = true, string cancelLabel = "Cancel")
        : base(title, 480)
    {
        var body = new StackPanel();
        var message = UiKit.Text(text);
        message.Margin = new Thickness(0, 0, 0, 6);
        body.Children.Add(message);

        var confirm = UiKit.Button(confirmLabel, danger ? "DangerButton" : "PrimaryButton", (_, _) =>
        {
            Confirmed = true;
            Close();
        });
        var cancel = UiKit.Button(cancelLabel, "TextButton", (_, _) => Close());
        SetBody(body, cancel, confirm);
    }

    public static bool Show(string title, string text, string confirmLabel = "Confirm", bool danger = true, string cancelLabel = "Cancel")
    {
        var dialog = new ConfirmDialog(title, text, confirmLabel, danger, cancelLabel);
        dialog.ShowDialog();
        return dialog.Confirmed;
    }
}

public enum ExitChoice
{
    Stay,
    Minimize,
    Quit,
}

public sealed class ExitPromptDialog : DialogBase
{
    public ExitChoice Choice { get; private set; } = ExitChoice.Stay;

    public ExitPromptDialog(MainViewModel vm) : base("Leave multdnstt?", 560)
    {
        var body = new StackPanel();
        var text = vm.IsVpnActive
            ? "Minimize keeps multdnstt running in the notification area with the tunnel active. Quit closes the application and disconnects the tunnel; Windows proxy settings and routes are restored."
            : "Minimize keeps multdnstt running in the notification area. Quit closes the application.";
        body.Children.Add(UiKit.Text(text));
        if (vm.IsElevated)
        {
            var hint = UiKit.Text("Quitting disconnects the tunnel, removes the Wintun adapter and restores the system proxy settings.", "Caption");
            hint.Margin = new Thickness(0, 10, 0, 0);
            body.Children.Add(hint);
        }

        var stay = UiKit.Button("Stay", "TextButton", (_, _) => { Choice = ExitChoice.Stay; Close(); });
        var minimize = UiKit.Button("Minimize", "TonalButton", (_, _) => { Choice = ExitChoice.Minimize; Close(); });
        var quit = UiKit.Button("Quit", "DangerButton", (_, _) => { Choice = ExitChoice.Quit; Close(); });
        SetBody(body, stay, minimize, quit);
    }
}

/// <summary>Confirms clearing every clone, or only the clones of one profile.</summary>
public sealed class ClearClonesDialog : DialogBase
{
    public bool Confirmed { get; private set; }
    public string? ProfileFilter { get; private set; }

    public ClearClonesDialog(List<CloneSpec> clones, List<Profile> profiles) : base("Remove tunnels", 500)
    {
        string? filter = null;
        var body = new StackPanel();
        var intro = UiKit.Text("Choose which tunnels to remove. Active sessions of removed tunnels are closed; profiles, resolvers and settings are preserved.", "Muted");
        intro.Margin = new Thickness(0, 0, 0, 10);
        body.Children.Add(intro);

        var panel = UiKit.ChipPanel();
        panel.Orientation = Orientation.Vertical;
        var group = "clear-clones-" + Guid.NewGuid().ToString("N");
        var all = UiKit.ChoiceChip($"All tunnels ({clones.Count})", group, true);
        all.Width = double.NaN;
        all.HorizontalAlignment = HorizontalAlignment.Stretch;
        all.HorizontalContentAlignment = HorizontalAlignment.Left;
        all.Margin = new Thickness(0, 0, 0, 6);
        panel.Children.Add(all);
        filter = null;

        var buttons = new List<(RadioButton Chip, string? ProfileId)>();
        all.Checked += (_, _) => filter = null;
        buttons.Add((all, null));

        var counts = clones.GroupBy(c => c.ProfileId).ToDictionary(g => g.Key, g => g.Count());
        foreach (var profile in profiles)
        {
            if (!counts.TryGetValue(profile.Id, out var count) || count == 0) continue;
            var chip = UiKit.ChoiceChip($"{profile.Name} ({count})", group, false);
            chip.HorizontalAlignment = HorizontalAlignment.Stretch;
            chip.HorizontalContentAlignment = HorizontalAlignment.Left;
            chip.Margin = new Thickness(0, 0, 0, 6);
            var pid = profile.Id;
            chip.Checked += (_, _) => filter = pid;
            panel.Children.Add(chip);
            buttons.Add((chip, pid));
        }
        body.Children.Add(panel);

        var confirm = UiKit.Button("Remove", "DangerButton", (_, _) =>
        {
            Confirmed = true;
            ProfileFilter = filter;
            Close();
        });
        var cancel = UiKit.Button("Cancel", "TextButton", (_, _) => Close());
        SetBody(body, cancel, confirm);
    }
}
