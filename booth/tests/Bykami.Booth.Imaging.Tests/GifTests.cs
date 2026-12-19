using SkiaSharp;
using Xunit;
namespace Bykami.Booth.Imaging.Tests;

public sealed class GifTests(ITestOutputHelper log) : IDisposable
{
    readonly string dir = Directory.CreateTempSubdirectory().FullName;
    public void Dispose() => Directory.Delete(dir, true);
    string Dest => Path.Combine(dir, "test.gif");

    string Source(int offset, bool solid = false)
    {
        string path = Path.Combine(dir, $"{offset}.jpg");
        using var image = new SKBitmap(320, 200);
        if (solid) image.Erase(new SKColor((byte)offset, (byte)offset, (byte)offset));
        else
        {
            image.Pixels = Enumerable.Range(0, 64000).Select(i =>
            {
                int x = (i % 320 + offset) % 320, y = i / 320;
                return new SKColor((byte)(32 + x / 2), (byte)(20 + y / 2), (byte)(60 + x / 4));
            }).ToArray();
        }
        ImagingFiles.Jpeg(image, path, 95);
        return path;
    }

    [Fact]
    public void RoundTrip()
    {
        string[] paths = [Source(0), Source(32), Source(64)];
        string bad = Path.Combine(dir, "bad.jpg");
        File.WriteAllText(bad, "bad");
        Assert.Throws<TooShortException>(() => Gif.Render([paths[0]], Dest));
        Assert.Throws<TooShortException>(() => Gif.Render([bad, paths[0]], Dest));
        Assert.False(File.Exists(Dest + ".part"));
        Gif.Render([bad, paths[0], bad, paths[1], paths[2]], Dest);
        using var codec = SKCodec.Create(Dest);
        Assert.Equal(3, codec.FrameCount);
        using var decoded = new SKBitmap(codec.Info.Width, codec.Info.Height);
        for (int i = 0; i < paths.Length; i++)
        {
            Assert.Equal(50, codec.FrameInfo[i].Duration);
            Assert.Equal(SKCodecResult.Success, codec.GetPixels(decoded.Info, decoded.GetPixels(), new SKCodecOptions(i)));
            var colors = decoded.Pixels;
            Assert.InRange(colors.Distinct().Count(), 2, 256);
            using var source = SKBitmap.Decode(paths[i]);
            static double Square(int d) => d * d;
            double mse = colors.Zip(source.Pixels, (a,b) => Square(a.Red-b.Red) + Square(a.Green-b.Green) + Square(a.Blue-b.Blue)).Average() / 3;
            double psnr = 10 * Math.Log10(65025 / mse);
            log.WriteLine($"PSNR {psnr:F2} dB");
            Assert.True(psnr >= 35);
        }
    }

    [Fact]
    public void StillThresholdIsInclusive()
    {
        Gif.Render([Source(32, true), Source(40, true), Source(48, true)], Dest);
        using var codec = SKCodec.Create(Dest);
        using var bitmap = new SKBitmap(320, 200);
        foreach (int i in Enumerable.Range(0, 3))
        {
            Assert.Equal(SKCodecResult.Success, codec.GetPixels(bitmap.Info, bitmap.GetPixels(), new SKCodecOptions(i)));
            Assert.Equal(i == 2 ? 48 : 32, bitmap.GetPixel(0,0).Red);
        }
    }

    [Fact]
    public void SheetUsesEveryOtherFrameAndShortestMovingCell()
    {
        var tpl = Template.Builtin().First();
        var still = Source(0);
        var cells = tpl.Cells.Select(_ => new SheetSource(still, [])).ToArray();
        cells[0] = new(still, [still, still, Source(40), still, still, still]);
        cells[1] = new(still, [still, still, "missing.jpg", still]);
        Gif.RenderSheet(tpl, cells, "asli", Dest);
        using var codec = SKCodec.Create(Dest);
        Assert.Equal(400, codec.Info.Height);
        Assert.Equal(2, codec.FrameCount);
        Assert.All(codec.FrameInfo, f => Assert.Equal(100, f.Duration));
    }
}
