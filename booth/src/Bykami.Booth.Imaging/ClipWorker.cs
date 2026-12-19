using Bykami.Booth.Core;
using Bykami.Booth.Core.Devices;
using SkiaSharp;

namespace Bykami.Booth.Imaging;

public sealed class ClipWorker(Store store, string root, Action<string> log)
{
    private readonly Dictionary<string, DateTimeOffset> retry = [];

    public void FileBurst(Photo photo, IReadOnlyList<LiveFrame> frames)
    {
        string id = store.PhotoId(photo.Hash) ?? throw new InvalidDataException("Missing photo");
        if (store.ByPhoto(id) != null) return;
        string dir = Clip.DirFor(photo.Session, id);
        string path = Path.Combine(root, dir);
        var good = new List<LiveFrame>();
        foreach (var frame in frames)
        {
            using var data = SKData.CreateCopy(frame.Jpeg.Span);
            using var codec = SKCodec.Create(data);
            if (codec?.EncodedFormat != SKEncodedImageFormat.Jpeg) continue;
            using var bitmap = new SKBitmap(codec.Info.Width, codec.Info.Height);
            if (codec.GetPixels(bitmap.Info, bitmap.GetPixels()) == SKCodecResult.Success) good.Add(frame);
        }
        if (good.Count < 2)
        {
            log("Clip skipped, fewer than two decodable frames");
            return;
        }

        Directory.CreateDirectory(path);
        for (int i = 0; i < good.Count; i++)
            File.WriteAllBytes(Path.Combine(path, $"{i + 1:D4}.jpg"), good[i].Jpeg.Span);
        store.Record(id, photo.Session, dir, good.Count, photo.Captured);
    }

    public void RenderOne()
    {
        var now = DateTimeOffset.UtcNow;
        var clip = store.Unrendered(retry.Count + 1)
            .FirstOrDefault(c => !retry.TryGetValue(c.Id, out var after) || now >= after);
        if (clip == null) return;
        try
        {
            if (clip.Dir != Clip.DirFor(clip.SessionId, clip.PhotoId) ||
                Path.GetFileName(clip.PhotoId) != clip.PhotoId || Path.GetFileName(clip.SessionId) != clip.SessionId ||
                clip.PhotoId is "." or ".." || clip.SessionId is "." or "..")
                throw new InvalidDataException("Invalid clip directory");
            string dir = Path.Combine(root, clip.Dir);
            // Existing Go bursts start at zero.
            int first = File.Exists(Path.Combine(dir, "0000.jpg")) ? 0 : 1;
            var paths = Enumerable.Range(first, clip.Frames).Select(i => Path.Combine(dir, $"{i:D4}.jpg")).ToArray();
            string gif = $"{clip.Dir}/clip.gif";
            Gif.Render(paths, Path.Combine(root, gif), Gif.LongEdge, Gif.Fps);
            store.SetGif(clip.Id, gif, DateTimeOffset.UtcNow.ToUnixTimeSeconds());
            retry.Remove(clip.Id);
        }
        catch (Exception e)
        {
            retry[clip.Id] = now.AddMinutes(1);
            log("Clip render failed " + e.GetType().Name);
        }
    }
}
