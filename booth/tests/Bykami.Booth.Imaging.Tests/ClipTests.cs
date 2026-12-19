using Bykami.Booth.Core;
using Bykami.Booth.Core.Devices;
using SkiaSharp;
using Xunit;

namespace Bykami.Booth.Imaging.Tests;

public sealed class ClipTests : IDisposable
{
    private readonly string root = Directory.CreateTempSubdirectory().FullName;
    public void Dispose() => Directory.Delete(root, true);

    [Fact]
    public void FilesOnlyDecodableFramesAndRendersOnce()
    {
        using var db = Store.Open(Path.Combine(root, "test.db"));
        var photo = new Photo(null, "hash", "unassigned/photo.jpg", 12, 900, 600, 123);
        db.Record(photo);
        string id = db.PhotoId(photo.Hash)!;
        var logs = new List<string>();
        var worker = new ClipWorker(db, root, logs.Add);
        using var bitmap = new SKBitmap(900, 600);
        LiveFrame Frame(SKColor color)
        {
            bitmap.Erase(color);
            using var jpeg = bitmap.Encode(SKEncodedImageFormat.Jpeg, 85);
            return new(jpeg.ToArray(), DateTimeOffset.UtcNow);
        }
        var bad = new LiveFrame(new byte[] { 1 }, default);
        var red = Frame(SKColors.Red);
        worker.FileBurst(photo, [red, bad]);
        Assert.Null(db.ByPhoto(id));
        Assert.Single(logs);
        worker.FileBurst(photo, [red, bad, Frame(SKColors.Blue)]);
        var clip = Assert.Single(db.Unrendered(1));
        Assert.Equal(123, clip.CapturedAt);
        Assert.Equal(2, clip.Frames);
        Assert.True(File.Exists(Path.Combine(root, clip.Dir, "0001.jpg")));
        worker.RenderOne();
        worker.RenderOne();
        Assert.Single(logs);
        var file = Path.Combine(root, db.ByPhoto(id)!.GifPath!);
        using var gif = SKCodec.Create(file);
        Assert.Equal(720, gif.Info.Width);
        Assert.Equal(480, gif.Info.Height);
        Assert.Equal(2, gif.FrameCount);
        Assert.All(gif.FrameInfo, f => Assert.Equal(50, f.Duration));
        Assert.Equal(0xf7, File.ReadAllBytes(file)[10]);
    }
}
