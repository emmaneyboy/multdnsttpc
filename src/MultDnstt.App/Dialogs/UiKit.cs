using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;

namespace MultDnstt.Dialogs;

/// <summary>Small helpers to build themed dialogs and form fields in code.</summary>
public static class UiKit
{
    public static Style Style(string key) => (Style)Application.Current.FindResource(key);

    public static T WithStyle<T>(this T element, string key) where T : FrameworkElement
    {
        element.Style = Style(key);
        return element;
    }

    public static TextBlock Text(string text, string styleKey = "")
    {
        var tb = new TextBlock { Text = text };
        if (!string.IsNullOrEmpty(styleKey)) tb.Style = Style(styleKey);
        return tb;
    }

    public static TextBox Input(string value)
    {
        return new TextBox { Text = value ?? "", Style = Style("InputBox") };
    }

    public static TextBox Multiline(string value, double minHeight = 80)
    {
        var tb = new TextBox { Text = value ?? "", Style = Style("MultilineBox"), MinHeight = minHeight };
        return tb;
    }

    public static StackPanel Column(double spacing = 0, params UIElement[] children)
    {
        var panel = new StackPanel { Orientation = Orientation.Vertical };
        foreach (var child in children)
        {
            if (child is FrameworkElement fe) fe.Margin = new Thickness(0, 0, 0, spacing);
            panel.Children.Add(child);
        }
        return panel;
    }

    public static StackPanel Row(double spacing, params UIElement[] children)
    {
        var panel = new StackPanel { Orientation = Orientation.Horizontal };
        for (var i = 0; i < children.Length; i++)
        {
            if (children[i] is FrameworkElement fe)
            {
                fe.Margin = new Thickness(0, 0, i == children.Length - 1 ? 0 : spacing, 0);
            }
            panel.Children.Add(children[i]);
        }
        return panel;
    }

    public static Grid TwoColumns(UIElement left, UIElement right, double spacing = 10)
    {
        var grid = new Grid();
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(spacing) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        Grid.SetColumn(left, 0);
        Grid.SetColumn(right, 2);
        grid.Children.Add(left);
        grid.Children.Add(right);
        return grid;
    }

    public static Border Card(UIElement child, Thickness? padding = null)
    {
        var border = new Border { Style = Style("Card"), Child = child };
        if (padding != null) border.Padding = padding.Value;
        return border;
    }

    public static Border Divider() => new() { Style = Style("Divider") };

    /// <summary>Label + control + optional supporting text.</summary>
    public static StackPanel Field(string label, FrameworkElement input, string? helper = null)
    {
        var panel = new StackPanel { Margin = new Thickness(0, 0, 0, 10) };
        panel.Children.Add(Text(label, "LabelText"));
        if (input is FrameworkElement fe) fe.Margin = new Thickness(0, 5, 0, 0);
        panel.Children.Add(input);
        if (!string.IsNullOrEmpty(helper))
        {
            var h = Text(helper, "Caption");
            h.Margin = new Thickness(0, 4, 0, 0);
            panel.Children.Add(h);
        }
        return panel;
    }

    public static StackPanel SwitchRow(string title, string subtitle, CheckBox checkBox)
    {
        var panel = new StackPanel { Margin = new Thickness(0, 0, 0, 10) };
        var grid = new Grid();
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var texts = new StackPanel { Margin = new Thickness(0, 0, 12, 0) };
        texts.Children.Add(Text(title, "LabelText"));
        texts.Children.Add(Text(subtitle, "Caption"));
        checkBox.Style = Style("SwitchCheckBox");
        checkBox.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(texts, 0);
        Grid.SetColumn(checkBox, 1);
        grid.Children.Add(texts);
        grid.Children.Add(checkBox);
        panel.Children.Add(grid);
        return panel;
    }

    public static CheckBox Switch(bool isChecked) => new() { IsChecked = isChecked, Style = Style("SwitchCheckBox") };

    public static WrapPanel ChipPanel() => new() { Margin = new Thickness(0, 4, 0, 4) };

    public static RadioButton ChoiceChip(string label, string groupName, bool isChecked)
    {
        return new RadioButton
        {
            Content = label,
            GroupName = groupName,
            IsChecked = isChecked,
            Style = Style("ChipRadio"),
        };
    }

    public static ToggleButton ToggleChip(string label, bool isChecked)
    {
        return new ToggleButton
        {
            Content = label,
            IsChecked = isChecked,
            Style = Style("ChipToggle"),
        };
    }

    public static Button Button(string text, string styleKey, RoutedEventHandler onClick, bool? enabled = null)
    {
        var button = new Button { Content = text, Style = Style(styleKey), MinWidth = 84 };
        if (enabled.HasValue) button.IsEnabled = enabled.Value;
        button.Click += onClick;
        return button;
    }
}

/// <summary>Password-style input with a reveal toggle (like Compose LabeledField isSecret).</summary>
public sealed class SecretInput
{
    private readonly TextBox _plain;
    private readonly PasswordBox _password;
    private readonly ToggleButton _toggle;

    public FrameworkElement Root { get; }
    public string Value => _plain.Text;

    public SecretInput(string initial)
    {
        _plain = UiKit.Input(initial ?? "");
        _password = new PasswordBox
        {
            Password = initial ?? "",
            Background = (Brush)Application.Current.FindResource("InputBrush"),
            Foreground = (Brush)Application.Current.FindResource("TextBrush"),
            BorderBrush = (Brush)Application.Current.FindResource("OutlineVariantBrush"),
            BorderThickness = new Thickness(1),
            Padding = new Thickness(8, 7, 8, 7),
            FontSize = 13,
        };
        _toggle = new ToggleButton { Content = "Show", Style = UiKit.Style("ChipToggle"), Margin = new Thickness(8, 0, 0, 0), VerticalAlignment = VerticalAlignment.Center };
        _plain.TextChanged += (_, _) => { if (_password.Password != _plain.Text) _password.Password = _plain.Text; };
        _password.PasswordChanged += (_, _) => { if (_plain.Text != _password.Password) _plain.Text = _password.Password; };
        _toggle.Checked += (_, _) =>
        {
            _plain.Visibility = Visibility.Visible;
            _password.Visibility = Visibility.Collapsed;
            _toggle.Content = "Hide";
        };
        _toggle.Unchecked += (_, _) =>
        {
            _plain.Visibility = Visibility.Collapsed;
            _password.Visibility = Visibility.Visible;
            _toggle.Content = "Show";
        };
        _plain.Visibility = Visibility.Collapsed;

        var grid = new Grid();
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        Grid.SetColumn(_password, 0);
        Grid.SetColumn(_plain, 0);
        Grid.SetColumn(_toggle, 1);
        grid.Children.Add(_password);
        grid.Children.Add(_plain);
        grid.Children.Add(_toggle);
        Root = grid;
    }
}

/// <summary>Common dialog window frame: scrollable body + right-aligned action buttons.</summary>
public abstract class DialogBase : Window
{
    protected DialogBase(string title, double width = 540)
    {
        Title = title;
        Width = width;
        Style = UiKit.Style("DialogWindow");
        var owner = Application.Current?.MainWindow;
        if (owner != null && owner.IsVisible)
        {
            Owner = owner;
            WindowStartupLocation = WindowStartupLocation.CenterOwner;
            if (owner.Icon != null) Icon = owner.Icon;
        }
        else
        {
            WindowStartupLocation = WindowStartupLocation.CenterScreen;
        }
        KeyDown += (_, e) =>
        {
            if (e.Key == Key.Escape) Close();
        };
        SourceInitialized += (_, _) => Services.ThemeManager.ApplyTitleBar(this);
    }

    protected void SetBody(UIElement body, params UIElement[] buttons)
    {
        var root = new Grid { Margin = new Thickness(22, 18, 22, 18) };
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var scroll = new ScrollViewer
        {
            Content = body,
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            MaxHeight = 590,
            Focusable = false,
        };
        Grid.SetRow(scroll, 0);
        root.Children.Add(scroll);

        var buttonRow = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 16, 0, 0) };
        foreach (var b in buttons)
        {
            if (b is FrameworkElement fe) fe.Margin = new Thickness(8, 0, 0, 0);
            buttonRow.Children.Add(b);
        }
        Grid.SetRow(buttonRow, 1);
        root.Children.Add(buttonRow);
        Content = root;
    }
}
