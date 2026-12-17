using System.Windows;
using System.Windows.Media;
using MultDnstt.Models;

namespace MultDnstt.Controls;

/// <summary>
/// Lightweight live throughput chart for Overview: upload and download rates
/// over the last ~90 telemetry samples (~70 seconds).
/// </summary>
public sealed class ThroughputGraph : FrameworkElement
{
    public static readonly DependencyProperty SamplesProperty = DependencyProperty.Register(
        nameof(Samples),
        typeof(IEnumerable<ThroughputSample>),
        typeof(ThroughputGraph),
        new FrameworkPropertyMetadata(null, FrameworkPropertyMetadataOptions.AffectsRender));

    public IEnumerable<ThroughputSample>? Samples
    {
        get => (IEnumerable<ThroughputSample>?)GetValue(SamplesProperty);
        set => SetValue(SamplesProperty, value);
    }

    protected override void OnRender(DrawingContext dc)
    {
        var width = ActualWidth;
        var height = ActualHeight;
        if (width <= 0 || height <= 0) return;

        var background = TryFindResource("SurfaceVariantSoftBrush") as Brush ?? Brushes.Transparent;
        var border = TryFindResource("CardBorderBrush") as Brush ?? Brushes.DimGray;
        dc.DrawRoundedRectangle(background, new Pen(border, 1), new Rect(0.5, 0.5, Math.Max(0, width - 1), Math.Max(0, height - 1)), 10, 10);

        const double padLeft = 10;
        const double padRight = 10;
        const double padTop = 12;
        const double padBottom = 12;
        var plotLeft = padLeft;
        var plotTop = padTop;
        var plotWidth = Math.Max(1, width - padLeft - padRight);
        var plotHeight = Math.Max(1, height - padTop - padBottom);

        var gridPen = new Pen(border, 1);
        dc.PushOpacity(0.35);
        for (var i = 1; i <= 3; i++)
        {
            var y = plotTop + plotHeight * i / 4.0;
            dc.DrawLine(gridPen, new Point(plotLeft, y), new Point(plotLeft + plotWidth, y));
        }
        dc.Pop();

        var samples = Samples?.ToList() ?? new List<ThroughputSample>();
        if (samples.Count < 2) return;

        var max = Math.Max(1024.0, samples.Max(s => Math.Max(s.TxBps, s.RxBps)));
        var txBrush = TryFindResource("PrimaryBrush") as Brush ?? Brushes.Teal;
        var rxBrush = TryFindResource("WarningBrush") as Brush ?? Brushes.Orange;

        DrawSeries(dc, samples, s => s.RxBps, max, plotLeft, plotTop, plotWidth, plotHeight, rxBrush, fill: true);
        DrawSeries(dc, samples, s => s.TxBps, max, plotLeft, plotTop, plotWidth, plotHeight, txBrush, fill: false);
    }

    private static void DrawSeries(
        DrawingContext dc,
        IReadOnlyList<ThroughputSample> samples,
        Func<ThroughputSample, double> value,
        double max,
        double left,
        double top,
        double width,
        double height,
        Brush brush,
        bool fill)
    {
        var count = samples.Count;
        var stepX = width / Math.Max(1, count - 1);
        var points = new List<Point>(count);
        for (var i = 0; i < count; i++)
        {
            var v = Math.Max(0, value(samples[i]));
            var x = left + i * stepX;
            var y = top + height - Math.Min(1.0, v / max) * height;
            points.Add(new Point(x, y));
        }

        if (fill && points.Count >= 2)
        {
            var geometry = new StreamGeometry();
            using (var ctx = geometry.Open())
            {
                ctx.BeginFigure(new Point(points[0].X, top + height), true, true);
                foreach (var p in points) ctx.LineTo(p, true, false);
                ctx.LineTo(new Point(points[^1].X, top + height), true, false);
            }
            geometry.Freeze();
            dc.PushOpacity(0.18);
            dc.DrawGeometry(brush, null, geometry);
            dc.Pop();
        }

        var linePen = new Pen(brush, fill ? 1.5 : 1.8)
        {
            LineJoin = PenLineJoin.Round,
            StartLineCap = PenLineCap.Round,
            EndLineCap = PenLineCap.Round,
        };
        for (var i = 1; i < points.Count; i++)
            dc.DrawLine(linePen, points[i - 1], points[i]);
    }
}
