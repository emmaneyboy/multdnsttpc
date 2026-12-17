using System.IO;
using System.Windows.Media.Imaging;
using QRCoder;

namespace MultDnstt.Services;

/// <summary>Generates high-contrast black-on-white QR codes for Hotshare URLs.</summary>
public static class QrCodeService
{
    public static byte[] GeneratePng(string text, int pixelsPerModule = 8)
    {
        var generator = new QRCodeGenerator();
        var data = generator.CreateQrCode(text, QRCodeGenerator.ECCLevel.M);
        var qr = new PngByteQRCode(data);
        return qr.GetGraphic(pixelsPerModule);
    }

    public static BitmapImage ToBitmapImage(byte[] png)
    {
        var image = new BitmapImage();
        using var stream = new MemoryStream(png);
        image.BeginInit();
        image.CacheOption = BitmapCacheOption.OnLoad;
        image.CreateOptions = BitmapCreateOptions.PreservePixelFormat;
        image.StreamSource = stream;
        image.EndInit();
        image.Freeze();
        return image;
    }
}
