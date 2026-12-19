using SkiaSharp;
using Xunit;
namespace Bykami.Booth.Imaging.Tests;

public sealed class GoldenTests(ITestOutputHelper log) : IDisposable
{
    readonly string dir = Directory.CreateTempSubdirectory().FullName;
    public void Dispose() => Directory.Delete(dir, true);
    static string Source(string name) => Path.Combine(AppContext.BaseDirectory, "Golden", name);
    static readonly string[] Photos = Enumerable.Range(0, 6).Select(i => Source($"{i}.jpg")).ToArray();

    [Fact]
    public void PudarOffsetsAreNormalized()
    {
        using var bitmap = new SKBitmap(1, 1);
        using var canvas = new SKCanvas(bitmap);
        using var filter = Template.Filter("pudar");
        using var paint = new SKPaint { Color = SKColors.Black, ColorFilter = filter };
        canvas.DrawPaint(paint);
        var p = bitmap.GetPixel(0, 0);
        log.WriteLine(p.ToString());
        Assert.Equal(23, p.Red);
        Assert.Equal(23, p.Green);
        Assert.InRange((int)p.Blue, 25, 26);
    }

    static int Diff(SKBitmap actual, SKBitmap expected, SKBitmap? basis = null)
    {
        Assert.Equal(expected.Info.Size, actual.Info.Size);
        var a = actual.GetPixelSpan();
        var b = expected.GetPixelSpan();
        var c = (basis ?? expected).GetPixelSpan();
        int max = 0;
        for (int i = 0; i < a.Length; i++)
        {
            int value = basis == null || i % 4 == 3 ? b[i] : (byte)(b[i] + c[i]);
            max = Math.Max(max, Math.Abs(a[i] - value));
        }
        return max;
    }

    [Fact]
    public void SheetsMatchGo()
    {
        var templates = Template.Builtin().ToList();
        Assert.Equal(7, templates.Count);
        int max = 0;
        foreach (var t in templates)
        {
            using var basis = SKBitmap.Decode(Source($"{t.Id}-asli.png"));
            foreach (string id in new[] { "asli", "sepia", "hitam-putih", "hangat", "dingin", "pudar" })
            {
                using var actual = t.Render(Photos, id);
                using var expected = SKBitmap.Decode(Source($"{t.Id}-{id}.png"));
                int diff = Diff(actual, expected, id == "asli" ? null : basis);
                log.WriteLine($"{t.Id} {id} {diff}");
                max = Math.Max(max, diff);
            }
        }
        Assert.InRange(max, 0, 2);
    }

    [Fact]
    public void Derivative()
    {
        string dest = Path.Combine(dir, "out.jpg");
        Assert.True(File.ReadAllBytes(Source("6.jpg")).AsSpan().IndexOf("Exif"u8) >= 0);
        Assert.Equal(new SKSizeI(2048, 1365), ImagingFiles.Derive(Source("6.jpg"), dest));
        var bytes = File.ReadAllBytes(dest);
        Assert.True(bytes.AsSpan().IndexOf("Exif"u8) < 0);
        // Luminance quantization table starts 5,3,4,4 at quality 85.
        Assert.True(bytes.AsSpan().IndexOf(new byte[] { 255, 219, 0, 67, 0, 5, 3, 4, 4 }) >= 0);
        using var expected = SKBitmap.Decode(Source("derived.jpg"));
        using var actual = SKBitmap.Decode(dest);
        int diff = Diff(actual, expected);
        log.WriteLine($"Derivative max {diff}");
        Assert.InRange(diff, 0, 5);
        Assert.False(File.Exists(dest + ".part"));
    }
}
