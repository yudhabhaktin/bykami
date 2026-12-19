using SkiaSharp;
namespace Bykami.Booth.Imaging;

public sealed class TooShortException() : Exception("Need two decodable frames");
public record SheetSource(string Still, string[] Frames);

public static class Gif
{
    public const int LongEdge = 720, Fps = 20, Seconds = 5, SheetLongEdge = 400, SheetFps = 10;

    internal static SKBitmap? TryRead(string path)
    {
        try { return ImagingFiles.Read(path); }
        catch (Exception e) when (e is IOException or InvalidDataException or UnauthorizedAccessException) { return null; }
    }

    public static void Render(IReadOnlyList<string> frames, string dest, int edge = LongEdge, int fps = Fps)
    {
        SKSizeI? size = null;
        Encode(frames.Count, i =>
        {
            using var img = TryRead(frames[i]);
            if (img == null) return null;
            size ??= ImagingFiles.Fit(img.Width, img.Height, edge > 0 ? edge : LongEdge);
            return img.Resize(size.Value, new SKSamplingOptions(SKFilterMode.Linear));
        }, dest, fps > 0 ? fps : Fps);
    }

    public static void RenderSheet(Template template, SheetSource[] cells, string filter, string dest,
        int edge = SheetLongEdge, int fps = SheetFps)
    {
        if (cells.Length != template.Cells.Length) throw new ArgumentException("Wrong cell count");
        if (fps <= 0) fps = SheetFps;
        int stride = Math.Max(1, Fps / fps);
        int n = cells.Select(c => c.Frames.Length).Where(k => k > 0).DefaultIfEmpty().Min();
        if (n / stride < 2) throw new TooShortException();
        if (edge <= 0) edge = SheetLongEdge;
        using var floor = template.RenderCore(cells.Select(c => c.Still).ToArray(), filter, edge, true, false);
        using var overlay = string.IsNullOrEmpty(template.Overlay) ? null : new SKBitmap(floor.Info);
        if (overlay != null)
        {
            using var canvas = new SKCanvas(overlay);
            template.Art(canvas, "overlay", SKBlendMode.Src);
        }
        Encode(n / stride, i =>
        {
            var work = floor.Copy();
            using var canvas = new SKCanvas(work);
            var paths = cells.Select(c => c.Frames.Length == 0 ? "" : c.Frames[i * stride]).ToArray();
            template.DrawCells(canvas, paths, filter, template.Scale(edge), true);
            if (overlay != null) canvas.DrawBitmap(overlay, 0, 0);
            return work;
        }, dest, fps);
    }

    private static void Encode(int n, Func<int, SKBitmap?> at, string dest, int fps)
    {
        if (n < 2) throw new TooShortException();
        var histogram = new Histogram();
        SKSizeI size = default;
        for (int i = 0; i < n; i += Math.Max(1, n / 24))
        {
            using var frame = at(i);
            if (frame == null) continue;
            size = frame.Info.Size;
            histogram.Add(frame.Pixels);
        }
        if (size.Width == 0) throw new TooShortException();
        var palette = histogram.Palette();
        var quantizer = new Quantizer(size.Width, size.Height, palette);
        ImagingFiles.Publish(dest, stream =>
        {
            using var writer = new BinaryWriter(stream, System.Text.Encoding.ASCII, true);
            void Word(int value) => writer.Write(checked((ushort)value));
            writer.Write("GIF89a"u8);
            Word(size.Width);
            Word(size.Height);
            writer.Write(new byte[] { 247, 0, 0 });
            foreach (var rgb in palette) writer.Write(rgb);
            writer.Write(new byte[(256 - palette.Length) * 3]);
            writer.Write((byte)33);
            writer.Write((byte)255);
            writer.Write("\u000bNETSCAPE2.0\u0003\u0001\0\0\0"u8);
            int seen = 0;
            for (int i = 0; i < n; i++)
            {
                using var frame = at(i);
                if (frame == null) continue;
                var (rect, data) = quantizer.Frame(frame.Pixels);
                writer.Write((byte)33);
                writer.Write(new byte[] { 249, 4, 5 });
                Word(100 / fps);
                writer.Write(new byte[] { 255, 0, 44 });
                Word(rect.Left);
                Word(rect.Top);
                Word(rect.Width);
                Word(rect.Height);
                writer.Write((byte)0);
                Compress(writer, data, rect, size.Width);
                seen++;
            }
            if (seen < 2) throw new TooShortException();
            writer.Write((byte)59);
        });
    }

    // GIF LZW codes are packed least-significant bit first in 255-byte sub-blocks.
    private static void Compress(BinaryWriter writer, byte[] data, SKRectI rect, int width)
    {
        writer.Write((byte)8);
        var table = new Dictionary<int, int>(4096);
        int bits = 9, buffer = 0, count = 0, used = 0;
        var block = new byte[255];
        void Flush()
        {
            writer.Write((byte)used);
            writer.Write(block, 0, used);
            used = 0;
        }
        void Emit(int code)
        {
            buffer |= code << count;
            count += bits;
            while (count >= 8)
            {
                block[used++] = (byte)buffer;
                if (used == 255) Flush();
                buffer >>= 8;
                count -= 8;
            }
            if (table.Count + 258 == 1 << bits && bits < 12) bits++;
        }
        Emit(256);
        int prefix = -1;
        for (int y = rect.Top; y < rect.Bottom; y++)
        for (int x = rect.Left; x < rect.Right; x++)
        {
            byte symbol = data[y * width + x];
            if (prefix < 0) { prefix = symbol; continue; }
            int key = prefix << 8 | symbol;
            if (table.TryGetValue(key, out int longer)) { prefix = longer; continue; }
            Emit(prefix);
            if (table.Count + 258 < 4096) table.Add(key, table.Count + 258);
            else
            {
                Emit(256);
                table.Clear();
                bits = 9;
            }
            prefix = symbol;
        }
        Emit(prefix);
        Emit(257);
        if (count > 0) block[used++] = (byte)buffer;
        if (used > 0) Flush();
        writer.Write((byte)0);
    }
}
