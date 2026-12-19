using SkiaSharp;

namespace Bykami.Booth.Imaging;

public static class ImagingFiles
{
    internal static SKBitmap Read(string path)
    {
        using var codec = SKCodec.Create(path);
        if (codec?.EncodedFormat != SKEncodedImageFormat.Jpeg) throw new InvalidDataException("Expected JPEG");
        var bitmap = new SKBitmap(codec.Info.Width, codec.Info.Height);
        if (codec.GetPixels(bitmap.Info, bitmap.GetPixels()) == SKCodecResult.Success) return bitmap;
        bitmap.Dispose();
        throw new InvalidDataException("Incomplete JPEG");
    }

    internal static void Publish(string path, Action<Stream> write)
    {
        Directory.CreateDirectory(Path.GetDirectoryName(Path.GetFullPath(path))!);
        string temp = path + ".part";
        try
        {
            using (var stream = File.Create(temp)) write(stream);
            File.Move(temp, path, true);
        }
        catch
        {
            File.Delete(temp);
            throw;
        }
    }

    public static void Jpeg(SKBitmap image, string path, int quality) =>
        Publish(path, stream =>
        {
            if (!image.Encode(stream, SKEncodedImageFormat.Jpeg, quality))
                throw new IOException("JPEG encoding failed");
        });

    internal static SKSizeI Fit(int w, int h, int limit)
    {
        int edge = Math.Max(w, h);
        return edge <= limit ? new(w, h) :
            new(Math.Max(1, (int)((long)w * limit / edge)), Math.Max(1, (int)((long)h * limit / edge)));
    }

    internal static readonly SKSamplingOptions Cubic = new(SKCubicResampler.CatmullRom);

    public static SKSizeI Derive(string source, string dest, int longEdge = 2048, int quality = 85)
    {
        using var image = Read(source);
        var size = Fit(image.Width, image.Height, longEdge > 0 ? longEdge : 2048);
        using var resized = size == image.Info.Size ? null : image.Resize(size, Cubic)
            ?? throw new IOException("Resize failed");
        Jpeg(resized ?? image, dest, quality > 0 ? quality : 85);
        return size;
    }
}
