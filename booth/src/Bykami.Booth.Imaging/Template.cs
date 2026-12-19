using System.Text.Json;
using System.Text.Json.Serialization;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Devices;
using SkiaSharp;

namespace Bykami.Booth.Imaging;

public sealed class TemplateSet(IEnumerable<Template> initial)
{
    private volatile IReadOnlyList<Template> current = initial.ToList().AsReadOnly();
    public IReadOnlyList<Template> All => current;
    public Template? ById(string id) => current.FirstOrDefault(t => t.Id == id);
    public void Store(params IEnumerable<Template>[] layers) =>
        current = layers.SelectMany(layer => layer).GroupBy(t => t.Id).Select(g => g.Last()).ToList().AsReadOnly();
}

public sealed class Template
{
    public const int Dpi = 300;
    public required string Name { get; init; }
    public required string Layout { get; init; }
    public required Cell[] Cells { get; init; }
    public string? Background { get; init; }
    public string? Overlay { get; init; }
    [JsonIgnore] public string Id { get; private set; } = "";
    private Func<string, Stream> open = null!;
    private static readonly JsonSerializerOptions Strict = new()
    {
        PropertyNameCaseInsensitive = true, UnmappedMemberHandling = JsonUnmappedMemberHandling.Disallow
    };

    public static SKSizeI SheetSize(string code)
    {
        var spec = Enum.GetValues<Core.Devices.Layout>().Select(PrintSpec.For).SingleOrDefault(s => s.Code == code)
            ?? throw new InvalidDataException("Unknown layout");
        return new(spec.Width, spec.Height);
    }

    private static Template Load(string id, Func<string, Stream> open)
    {
        using var stream = open("template.json");
        var t = JsonSerializer.Deserialize<Template>(stream, Strict) ?? throw new InvalidDataException();
        var size = SheetSize(t.Layout);
        if (string.IsNullOrEmpty(t.Name) || t.Cells is not { Length: > 0 } ||
            t.Cells.Any(c => c == null || c.W <= 0 || c.H <= 0 || c.X < 0 || c.Y < 0 ||
                c.X > size.Width - c.W || c.Y > size.Height - c.H))
            throw new InvalidDataException($"Invalid template {id}");
        t.Id = id;
        t.open = open;
        return t;
    }

    public static IEnumerable<Template> LoadDir(string directory)
    {
        if (!Directory.Exists(directory)) yield break;
        foreach (var dir in Directory.GetDirectories(directory).Order(StringComparer.Ordinal))
            yield return Load(Path.GetFileName(dir), name => File.OpenRead(Path.Combine(dir, name)));
    }

    public static IEnumerable<Template> Builtin()
    {
        var assembly = typeof(Template).Assembly;
        var names = assembly.GetManifestResourceNames().ToDictionary(n => n.Replace('\\', '/'));
        foreach (var key in names.Keys.Where(k => k.EndsWith("/template.json")).Order(StringComparer.Ordinal))
        {
            var folder = key[..^"template.json".Length];
            yield return Load(folder.Split('/')[1], name => assembly.GetManifestResourceStream(names[folder + name])!);
        }
    }

    public Stream Asset(string kind)
    {
        var name = kind switch { "background" => Background, "overlay" => Overlay, _ => null };
        if (string.IsNullOrEmpty(name)) throw new FileNotFoundException(kind);
        if (name.Contains('\\') || name.Contains(':') || name.Split('/').Any(s => s is "" or "." or ".." || s.EndsWith(' ') || s.EndsWith('.')) ||
            Path.GetExtension(name).ToLowerInvariant() is not (".png" or ".jpg" or ".jpeg"))
            throw new InvalidDataException("Invalid template asset");
        return open(name);
    }

    public static SKColorFilter? Filter(string id) => id switch
    {
        "hitam-putih" => SKColorFilter.CreateColorMatrix([.2126f,.7152f,.0722f,0,0, .2126f,.7152f,.0722f,0,0, .2126f,.7152f,.0722f,0,0, 0,0,0,1,0]),
        "sepia" => SKColorFilter.CreateColorMatrix([.393f,.769f,.189f,0,0, .349f,.686f,.168f,0,0, .272f,.534f,.131f,0,0, 0,0,0,1,0]),
        "hangat" => SKColorFilter.CreateColorMatrix([1.10f,.04f,0,0,.01f, .02f,1.02f,0,0,0, 0,.02f,.90f,0,0, 0,0,0,1,0]),
        "dingin" => SKColorFilter.CreateColorMatrix([.92f,0,.02f,0,0, 0,1,.02f,0,0, .02f,.04f,1.12f,0,.01f, 0,0,0,1,0]),
        "pudar" => SKColorFilter.CreateColorMatrix([.86f,0,0,0,.09f, 0,.86f,0,0,.09f, 0,0,.88f,0,.10f, 0,0,0,1,0]),
        _ => null // asli, including unknown filter IDs
    };

    public static void DrawCover(SKCanvas canvas, SKRectI cell, SKBitmap bitmap, SKPaint paint)
    {
        double scale = Math.Max((double)cell.Width / bitmap.Width, (double)cell.Height / bitmap.Height);
        int w = Math.Max(1, (int)(cell.Width / scale)), h = Math.Max(1, (int)(cell.Height / scale));
        var src = SKRect.Create((bitmap.Width - w) / 2, (bitmap.Height - h) / 2, w, h);
        using var image = SKImage.FromBitmap(bitmap);
        canvas.DrawImage(image, src, cell, ImagingFiles.Cubic, paint);
    }

    public SKBitmap Preview(IEnumerable<string> paths, string filter, int edge) =>
        RenderCore(paths.Concat(Enumerable.Repeat("", Cells.Length)).Take(Cells.Length).ToArray(), filter, edge, true, true);

    public SKBitmap Render(IReadOnlyList<string> photos, string filter, int longEdge = 0) =>
        RenderCore(photos, filter, longEdge, false, true);

    internal SKBitmap RenderCore(IReadOnlyList<string> photos, string filter, int longEdge, bool fallback, bool overlay)
    {
        if (photos.Count != Cells.Length) throw new ArgumentException("Wrong photo count");
        var size = SheetSize(Layout);
        double scale = Scale(longEdge);
        var sheet = new SKBitmap((int)(size.Width * scale), (int)(size.Height * scale));
        try
        {
            using var canvas = new SKCanvas(sheet);
            canvas.Clear(SKColors.White);
            if (!string.IsNullOrEmpty(Background)) Art(canvas, "background", SKBlendMode.Src);
            DrawCells(canvas, photos, filter, scale, fallback);
            if (overlay && !string.IsNullOrEmpty(Overlay)) DrawOverlay(sheet, canvas);
            return sheet;
        }
        catch
        {
            sheet.Dispose();
            throw;
        }
    }

    internal double Scale(int edge)
    {
        var size = SheetSize(Layout);
        return edge <= 0 ? 1 : Math.Min(1, (double)edge / Math.Max(size.Width, size.Height));
    }

    private void DrawOverlay(SKBitmap sheet, SKCanvas canvas)
    {
        using var stream = Asset("overlay");
        using var codec = SKCodec.Create(stream) ?? throw new InvalidDataException("overlay");
        if (codec.Info.Size != sheet.Info.Size)
        {
            Art(canvas, "overlay", SKBlendMode.SrcOver);
            return;
        }

        // At print size x/image/draw uses 16-bit premultiplication and truncates
        // only after SrcOver. An 8-bit premultiplied intermediate rounds twice.
        using var art = new SKBitmap(sheet.Info.WithAlphaType(SKAlphaType.Unpremul));
        if (codec.GetPixels(art.Info, art.GetPixels()) != SKCodecResult.Success)
            throw new InvalidDataException("overlay");
        canvas.Flush();
        var src = art.GetPixelSpan();
        var dst = sheet.GetPixelSpan();
        for (int i = 0; i < src.Length; i += 4)
        {
            int alpha = src[i + 3] * 257;
            if (alpha == 0) continue;
            if (alpha == 65535)
            {
                src.Slice(i, 4).CopyTo(dst.Slice(i, 4));
                continue;
            }
            for (int c = 0; c < 4; c++)
            {
                int over = c == 3 ? alpha : src[i + c] * alpha / 255;
                dst[i + c] = (byte)((dst[i + c] * (65535 - alpha) / 255 + over) >> 8);
            }
        }
        sheet.NotifyPixelsChanged();
    }

    internal void Art(SKCanvas canvas, string kind, SKBlendMode blend)
    {
        using var stream = Asset(kind);
        using var image = SKImage.FromEncodedData(stream) ?? throw new InvalidDataException(kind);
        using var paint = new SKPaint { BlendMode = blend };
        canvas.DrawImage(image, canvas.DeviceClipBounds, ImagingFiles.Cubic, paint);
    }

    internal void DrawCells(SKCanvas canvas, IReadOnlyList<string> photos, string filter, double scale, bool fallback)
    {
        int Scaled(int n) => (int)(n * scale);
        using var matrix = Filter(filter);
        using var paint = new SKPaint { ColorFilter = matrix, BlendMode = SKBlendMode.Src };
        for (int i = 0; i < Cells.Length; i++)
        {
            var c = Cells[i];
            if (fallback && string.IsNullOrEmpty(photos[i])) continue;
            using var photo = fallback ? Gif.TryRead(photos[i]) : ImagingFiles.Read(photos[i]);
            if (photo == null) continue;
            DrawCover(canvas, SKRectI.Create(Scaled(c.X), Scaled(c.Y), Scaled(c.W), Scaled(c.H)), photo, paint);
        }
    }

    public SKSizeI Sheet(IReadOnlyList<string> photos, string filter, string dest)
    {
        using var result = Render(photos, filter);
        ImagingFiles.Jpeg(result, dest, 95);
        return result.Info.Size;
    }
}
