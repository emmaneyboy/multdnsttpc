using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using Microsoft.Win32;
using MultDnstt.Models;

namespace MultDnstt.Dialogs;

internal static class ChipLists
{
    /// <summary>Multi-select resolver chips; returns the panel and a live selected-id set.</summary>
    public static (WrapPanel Panel, HashSet<string> Selected) ResolverChips(IEnumerable<ResolverEntry> resolvers, IEnumerable<string> selectedIds)
    {
        var selected = new HashSet<string>(selectedIds);
        var panel = UiKit.ChipPanel();
        foreach (var resolver in resolvers)
        {
            var label = string.IsNullOrWhiteSpace(resolver.Name) ? resolver.Address : resolver.Name;
            var chip = UiKit.ToggleChip(label, selected.Contains(resolver.Id));
            var id = resolver.Id;
            chip.Checked += (_, _) => selected.Add(id);
            chip.Unchecked += (_, _) => selected.Remove(id);
            panel.Children.Add(chip);
        }
        if (panel.Children.Count == 0)
            panel.Children.Add(UiKit.Text("No resolvers defined yet — add some on the Resolvers page.", "Caption"));
        return (panel, selected);
    }

    public static WrapPanel ProfileChips(IEnumerable<Profile> profiles, string? selectedId, Action<string> onSelect, string group)
    {
        var panel = UiKit.ChipPanel();
        foreach (var profile in profiles)
        {
            var label = string.IsNullOrWhiteSpace(profile.Name)
                ? (string.IsNullOrWhiteSpace(profile.Domain) ? "(unnamed)" : profile.Domain)
                : profile.Name;
            var chip = UiKit.ChoiceChip(label, group, profile.Id == selectedId);
            var id = profile.Id;
            chip.Checked += (_, _) => onSelect(id);
            panel.Children.Add(chip);
        }
        if (panel.Children.Count == 0)
            panel.Children.Add(UiKit.Text("No profiles yet — create one on the Profiles page first.", "Caption"));
        return panel;
    }
}

public sealed class ProfileDialog : DialogBase
{
    public Profile? Result { get; private set; }

    public ProfileDialog(Profile? initial, IReadOnlyList<ResolverEntry> resolvers)
        : base(initial == null ? "New profile" : "Edit profile", 580)
    {
        var b = initial?.Clone() ?? new Profile();
        var name = UiKit.Input(b.Name);
        var domain = UiKit.Input(b.Domain);
        var publicKey = UiKit.Input(b.PublicKey);
        var sshHost = UiKit.Input(b.SshHost);
        var sshPort = UiKit.Input(b.SshPort.ToString());
        var sshUser = UiKit.Input(b.SshUser);
        var sshPassword = new SecretInput(b.SshPassword);
        var sshPrivateKey = UiKit.Multiline(b.SshPrivateKey, 90);
        var keepAlive = UiKit.Input(b.KeepAliveTarget);
        var notes = UiKit.Multiline(b.Notes, 60);
        var (resolverPanel, selectedResolvers) = ChipLists.ResolverChips(resolvers, b.ResolverIds);

        var save = UiKit.Button("Save", "PrimaryButton", (_, _) => { });
        var cancel = UiKit.Button("Cancel", "TextButton", (_, _) => Close());

        void UpdateEnabled()
        {
            save.IsEnabled = !string.IsNullOrWhiteSpace(name.Text)
                             && !string.IsNullOrWhiteSpace(domain.Text)
                             && !string.IsNullOrWhiteSpace(publicKey.Text);
        }
        name.TextChanged += (_, _) => UpdateEnabled();
        domain.TextChanged += (_, _) => UpdateEnabled();
        publicKey.TextChanged += (_, _) => UpdateEnabled();
        UpdateEnabled();

        save.Click += (_, _) =>
        {
            var port = int.TryParse(sshPort.Text.Trim(), out var p) ? Math.Clamp(p, 1, 65535) : 22;
            var copy = b.Clone();
            copy.Name = name.Text.Trim();
            copy.Domain = domain.Text.Trim();
            copy.PublicKey = publicKey.Text.Trim();
            copy.SshHost = sshHost.Text.Trim();
            copy.SshPort = port;
            copy.SshUser = string.IsNullOrWhiteSpace(sshUser.Text) ? "root" : sshUser.Text.Trim();
            copy.SshPassword = sshPassword.Value;
            copy.SshPrivateKey = sshPrivateKey.Text;
            copy.KeepAliveTarget = keepAlive.Text.Trim();
            copy.Notes = notes.Text.Trim();
            copy.ResolverIds = selectedResolvers.ToList();
            Result = copy;
            Close();
        };

        var body = new StackPanel();
        body.Children.Add(UiKit.Field("Profile name", name, "e.g. Amsterdam A"));
        body.Children.Add(UiKit.Field("dnstt tunnel domain", domain, "Root of the delegated tunnel zone on the server"));
        body.Children.Add(UiKit.Field("dnstt public key (hex)", publicKey, "The server's server.pub value (64 hex characters)"));
        body.Children.Add(UiKit.Divider());
        var sshLabel = UiKit.Text("SSH transport", "LabelText");
        sshLabel.Margin = new Thickness(0, 4, 0, 8);
        body.Children.Add(sshLabel);
        body.Children.Add(UiKit.Field("SSH host (server side)", sshHost, "Usually 127.0.0.1: the SSH server as seen by dnstt-server"));
        body.Children.Add(UiKit.Field("SSH port", sshPort));
        body.Children.Add(UiKit.Field("SSH user", sshUser, "Defaults to root when empty"));
        body.Children.Add(UiKit.Field("SSH password", sshPassword.Root));
        body.Children.Add(UiKit.Field("SSH private key (PEM/OpenSSH)", sshPrivateKey, "Optional; used instead of / in addition to the password"));
        body.Children.Add(UiKit.Divider());
        body.Children.Add(UiKit.Field("Keep-alive target override", keepAlive, "Leave empty to use the global keep-alive target"));
        body.Children.Add(UiKit.Field("Notes", notes));
        var resLabel = UiKit.Text("Default resolvers for tunnels", "LabelText");
        resLabel.Margin = new Thickness(0, 2, 0, 4);
        body.Children.Add(resLabel);
        body.Children.Add(resolverPanel);

        SetBody(body, cancel, save);
    }
}

public sealed class ResolverDialog : DialogBase
{
    public ResolverEntry? Result { get; private set; }

    public ResolverDialog(ResolverEntry? initial) : base(initial == null ? "New resolver" : "Edit resolver", 500)
    {
        var b = initial?.Clone() ?? new ResolverEntry { Type = "udp" };
        var name = UiKit.Input(b.Name);
        var address = UiKit.Input(b.Address);
        var enabled = UiKit.Switch(b.Enabled);
        var helper = UiKit.Text("", "Caption");
        var type = b.Type is "dot" or "doh" ? b.Type : "udp";

        void UpdatePlaceholder()
        {
            helper.Text = type switch
            {
                "doh" => "Full DoH URL (RFC 8484), for example https://cloudflare-dns.com/dns-query",
                "dot" => "DoT endpoint as host:853",
                _ => "Plain UDP resolver as host:53",
            };
        }
        UpdatePlaceholder();

        var group = "resolver-type-" + Guid.NewGuid().ToString("N");
        var udpChip = UiKit.ChoiceChip("UDP", group, type == "udp");
        var dotChip = UiKit.ChoiceChip("DoT", group, type == "dot");
        var dohChip = UiKit.ChoiceChip("DoH", group, type == "doh");
        udpChip.Checked += (_, _) => { type = "udp"; UpdatePlaceholder(); };
        dotChip.Checked += (_, _) => { type = "dot"; UpdatePlaceholder(); };
        dohChip.Checked += (_, _) => { type = "doh"; UpdatePlaceholder(); };
        var typePanel = UiKit.ChipPanel();
        typePanel.Children.Add(udpChip);
        typePanel.Children.Add(dotChip);
        typePanel.Children.Add(dohChip);

        var save = UiKit.Button("Save", "PrimaryButton", (_, _) => { });
        var cancel = UiKit.Button("Cancel", "TextButton", (_, _) => Close());
        void UpdateEnabled() => save.IsEnabled = !string.IsNullOrWhiteSpace(address.Text);
        address.TextChanged += (_, _) => UpdateEnabled();
        UpdateEnabled();

        save.Click += (_, _) =>
        {
            var copy = b.Clone();
            copy.Name = string.IsNullOrWhiteSpace(name.Text) ? address.Text.Trim() : name.Text.Trim();
            copy.Address = address.Text.Trim();
            copy.Type = type;
            copy.Enabled = enabled.IsChecked == true;
            Result = copy;
            Close();
        };

        var body = new StackPanel();
        body.Children.Add(UiKit.Field("Name", name, "e.g. Cloudflare"));
        var typeLabel = UiKit.Text("Type", "LabelText");
        typeLabel.Margin = new Thickness(0, 2, 0, 2);
        body.Children.Add(typeLabel);
        body.Children.Add(typePanel);
        body.Children.Add(UiKit.Field("Endpoint", address));
        helper.Margin = new Thickness(0, 4, 0, 6);
        body.Children.Add(helper);
        body.Children.Add(UiKit.SwitchRow("Enabled", "Disabled resolvers are never assigned", enabled));

        SetBody(body, cancel, save);
    }
}

public sealed class CloneDialog : DialogBase
{
    public CloneSpec? Result { get; private set; }

    public CloneDialog(CloneSpec initial, IReadOnlyList<Profile> profiles, IReadOnlyList<ResolverEntry> resolvers)
        : base("Edit tunnel", 600)
    {
        var b = initial.Clone();
        var name = UiKit.Input(b.Name);
        var profileId = b.ProfileId;
        var enabled = UiKit.Switch(b.Enabled);
        var priority = UiKit.Input(b.Priority.ToString());
        var weight = UiKit.Input(b.Weight.ToString());
        var (resolverPanel, selectedResolvers) = ChipLists.ResolverChips(resolvers, b.ResolverIds);

        var profilePanel = ChipLists.ProfileChips(profiles, profileId, id => profileId = id, "clone-profile-" + Guid.NewGuid().ToString("N"));

        var o = b.Overrides.Clone();
        var oDomain = UiKit.Input(o.Domain);
        var oPublicKey = UiKit.Input(o.PublicKey);
        var oSshHost = UiKit.Input(o.SshHost);
        var oSshPort = UiKit.Input(o.SshPort.ToString());
        var oSshUser = UiKit.Input(o.SshUser);
        var oSshPassword = new SecretInput(o.SshPassword);
        var oSshKey = UiKit.Multiline(o.SshPrivateKey, 64);
        var oKeepAlive = UiKit.Input(o.KeepAliveTarget);

        var save = UiKit.Button("Save", "PrimaryButton", (_, _) => { });
        var cancel = UiKit.Button("Cancel", "TextButton", (_, _) => Close());
        void UpdateEnabled() => save.IsEnabled = !string.IsNullOrWhiteSpace(name.Text) && !string.IsNullOrWhiteSpace(profileId);
        name.TextChanged += (_, _) => UpdateEnabled();
        UpdateEnabled();

        save.Click += (_, _) =>
        {
            var copy = b.Clone();
            copy.Name = name.Text.Trim();
            copy.ProfileId = profileId;
            copy.Enabled = enabled.IsChecked == true;
            copy.Priority = Math.Max(1, int.TryParse(priority.Text.Trim(), out var pr) ? pr : 10);
            copy.Weight = Math.Clamp(int.TryParse(weight.Text.Trim(), out var w) ? w : 1, 1, 10);
            copy.ResolverIds = selectedResolvers.ToList();
            copy.Overrides = new CloneOverrides
            {
                Domain = oDomain.Text.Trim(),
                PublicKey = oPublicKey.Text.Trim(),
                SshHost = oSshHost.Text.Trim(),
                SshPort = Math.Max(0, int.TryParse(oSshPort.Text.Trim(), out var sp) ? sp : 0),
                SshUser = oSshUser.Text.Trim(),
                SshPassword = oSshPassword.Value,
                SshPrivateKey = oSshKey.Text,
                KeepAliveTarget = oKeepAlive.Text.Trim(),
            };
            Result = copy;
            Close();
        };

        var body = new StackPanel();
        body.Children.Add(UiKit.Field("Tunnel name", name));
        var parentLabel = UiKit.Text("Profile", "LabelText");
        parentLabel.Margin = new Thickness(0, 2, 0, 4);
        body.Children.Add(parentLabel);
        body.Children.Add(profilePanel);
        body.Children.Add(UiKit.SwitchRow("Enabled", "Disabled tunnels remain configured but stay idle", enabled));
        body.Children.Add(UiKit.TwoColumns(
            UiKit.Field("Priority (lower wins)", priority),
            UiKit.Field("Weight", weight)));
        var resLabel = UiKit.Text("Assigned resolvers", "LabelText");
        resLabel.Margin = new Thickness(0, 2, 0, 4);
        body.Children.Add(resLabel);
        body.Children.Add(resolverPanel);
        body.Children.Add(UiKit.Divider());
        var ovLabel = UiKit.Text("Overrides", "LabelText");
        ovLabel.Margin = new Thickness(0, 4, 0, 8);
        body.Children.Add(ovLabel);
        body.Children.Add(UiKit.Field("Domain override", oDomain));
        body.Children.Add(UiKit.Field("Public key override", oPublicKey));
        body.Children.Add(UiKit.Field("SSH host override", oSshHost));
        body.Children.Add(UiKit.Field("SSH port override (0 = inherit)", oSshPort));
        body.Children.Add(UiKit.Field("SSH user override", oSshUser));
        body.Children.Add(UiKit.Field("SSH password override", oSshPassword.Root));
        body.Children.Add(UiKit.Field("SSH private key override", oSshKey));
        body.Children.Add(UiKit.Field("Keep-alive target override", oKeepAlive));

        SetBody(body, cancel, save);
    }
}

public sealed class AddCloneDialog : DialogBase
{
    public bool Confirmed { get; private set; }
    public string ProfileId { get; private set; } = "";
    public int Count { get; private set; } = 1;

    public AddCloneDialog(IReadOnlyList<Profile> profiles, string? defaultProfileId)
        : base("Add tunnels", 500)
    {
        var profileId = defaultProfileId != null && profiles.Any(p => p.Id == defaultProfileId)
            ? defaultProfileId
            : profiles.FirstOrDefault()?.Id ?? "";
        var count = 1;
        var countText = UiKit.Text("1", "CardTitle");
        countText.TextWrapping = TextWrapping.NoWrap;
        countText.MinWidth = 24;
        countText.TextAlignment = TextAlignment.Center;

        var body = new StackPanel();
        var sourceLabel = UiKit.Text("Source profile", "LabelText");
        sourceLabel.Margin = new Thickness(0, 0, 0, 6);
        body.Children.Add(sourceLabel);
        var profilePanel = ChipLists.ProfileChips(profiles, profileId, id => profileId = id, "add-clone-profile-" + Guid.NewGuid().ToString("N"));
        profilePanel.Orientation = Orientation.Vertical;
        foreach (var child in profilePanel.Children.OfType<RadioButton>())
        {
            child.HorizontalAlignment = HorizontalAlignment.Stretch;
            child.HorizontalContentAlignment = HorizontalAlignment.Left;
            child.Margin = new Thickness(0, 0, 0, 6);
        }
        body.Children.Add(profilePanel);

        var countRow = new StackPanel { Orientation = Orientation.Horizontal, Margin = new Thickness(0, 8, 0, 0) };
        var countLabel = UiKit.Text("Number of tunnels");
        countLabel.VerticalAlignment = VerticalAlignment.Center;
        countLabel.Margin = new Thickness(0, 0, 16, 0);
        var minus = UiKit.Button("−", "OutlineButton", (_, _) =>
        {
            count = Math.Max(1, count - 1);
            countText.Text = count.ToString();
        });
        minus.MinWidth = 40;
        var plus = UiKit.Button("+", "OutlineButton", (_, _) =>
        {
            count = Math.Min(20, count + 1);
            countText.Text = count.ToString();
        });
        plus.MinWidth = 40;
        countRow.Children.Add(countLabel);
        countRow.Children.Add(minus);
        countRow.Children.Add(countText);
        countRow.Children.Add(plus);
        body.Children.Add(countRow);

        var addButton = UiKit.Button("Add", "PrimaryButton", (_, _) => { });
        var cancel = UiKit.Button("Cancel", "TextButton", (_, _) => Close());
        addButton.IsEnabled = !string.IsNullOrWhiteSpace(profileId);
        addButton.Click += (_, _) =>
        {
            ProfileId = profileId;
            Count = count;
            Confirmed = true;
            Close();
        };
        SetBody(body, cancel, addButton);
    }
}

public sealed class ImportDialog : DialogBase
{
    public string Raw { get; private set; } = "";

    public ImportDialog() : base("Import profiles", 560)
    {
        var input = UiKit.Multiline("", 170);
        input.MaxHeight = 260;
        var info = UiKit.Text("Imported profiles are added to the existing set; nothing is removed. Legacy backup files are accepted, and only their profiles are imported.", "Muted");
        info.Margin = new Thickness(0, 8, 0, 0);
        var import = UiKit.Button("Import", "PrimaryButton", (_, _) => { });
        var cancel = UiKit.Button("Cancel", "TextButton", (_, _) => Close());
        import.IsEnabled = false;
        input.TextChanged += (_, _) => import.IsEnabled = !string.IsNullOrWhiteSpace(input.Text);
        import.Click += (_, _) =>
        {
            Raw = input.Text;
            Close();
        };

        var body = new StackPanel();
        body.Children.Add(UiKit.Field("Paste profile JSON or multdnstt://profile/… string", input));
        body.Children.Add(info);
        SetBody(body, cancel, import);
    }
}

/// <summary>Profile-only export: shareable string + JSON with copy/save actions.</summary>
public sealed class ProfileExportDialog : DialogBase
{
    public ProfileExportDialog(string title, string json, string shareString) : base(title, 620)
    {
        var info = UiKit.Text("Only profile details are exported (dnstt domain, public key and SSH credentials). Tunnels, resolvers and settings are not included. The payload contains secrets and should be handled as sensitive.", "Muted");
        info.Margin = new Thickness(0, 0, 0, 10);

        var shareBox = UiKit.Multiline(shareString, 84);
        shareBox.IsReadOnly = true;
        shareBox.MaxHeight = 120;
        var jsonBox = UiKit.Multiline(json, 190);
        jsonBox.IsReadOnly = true;
        jsonBox.MaxHeight = 260;

        var body = new StackPanel();
        body.Children.Add(info);
        var shareLabel = UiKit.Text("Shareable string", "LabelText");
        shareLabel.Margin = new Thickness(0, 0, 0, 4);
        body.Children.Add(shareLabel);
        shareBox.Margin = new Thickness(0, 0, 0, 10);
        body.Children.Add(shareBox);
        var jsonLabel = UiKit.Text("JSON", "LabelText");
        jsonLabel.Margin = new Thickness(0, 0, 0, 4);
        body.Children.Add(jsonLabel);
        body.Children.Add(jsonBox);

        var save = UiKit.Button("Save JSON…", "OutlineButton", (_, _) =>
        {
            var dialog = new SaveFileDialog
            {
                Title = "Save profile export",
                FileName = "multdnstt-profiles.json",
                Filter = "JSON files (*.json)|*.json|All files (*.*)|*.*",
                DefaultExt = ".json",
            };
            if (dialog.ShowDialog(this) == true)
            {
                try
                {
                    File.WriteAllText(dialog.FileName, json);
                    Close();
                }
                catch (Exception ex)
                {
                    MessageBox.Show(this, "Could not save file: " + ex.Message, "multdnstt", MessageBoxButton.OK, MessageBoxImage.Warning);
                }
            }
        });
        var copyShare = UiKit.Button("Copy share string", "TonalButton", (_, _) => CopyToClipboard(shareString));
        var copyJson = UiKit.Button("Copy JSON", "PrimaryButton", (_, _) => CopyToClipboard(json));
        var close = UiKit.Button("Close", "TextButton", (_, _) => Close());
        SetBody(body, close, copyShare, copyJson, save);
    }

    private void CopyToClipboard(string text)
    {
        try
        {
            Clipboard.SetText(text);
        }
        catch
        {
            // Clipboard can be locked by another process; ignore.
        }
    }
}
