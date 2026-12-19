#if WINDOWS
using System.Runtime.InteropServices.WindowsRuntime;
using Bykami.Booth.Core.Devices;
using SkiaSharp;
using Windows.Media.Capture;
using Windows.Media.Capture.Frames;
using Windows.Media.MediaProperties;
using Windows.Storage.Streams;

namespace Bykami.Booth.Devices.Windows;

internal sealed class MediaCaptureSource(MediaFrameSourceGroup group) : IWebcamSource
{
    readonly MediaCapture capture = new();
    MediaFrameReader? reader;
    byte[] pixels = [];
    public event Action<Exception>? Failed;

    static bool Color(MediaFrameSourceInfo info) => info.SourceKind == MediaFrameSourceKind.Color &&
        info.MediaStreamType is MediaStreamType.VideoPreview or MediaStreamType.VideoRecord;

    public static async Task<WebcamInfo[]> FindAsync(CancellationToken ct)
    {
        var groups = await MediaFrameSourceGroup.FindAllAsync().AsTask(ct);
        return groups.Where(g => g.SourceInfos.Any(Color))
            .Select(g => new WebcamInfo(g.Id, g.DisplayName, () => new MediaCaptureSource(g))).ToArray();
    }

    void OnFailed(MediaCapture sender, MediaCaptureFailedEventArgs args) =>
        Failed?.Invoke(new Exception("MediaCapture failed") { HResult = unchecked((int)args.Code) });

    public async Task StartAsync(CancellationToken ct)
    {
        capture.Failed += OnFailed;
        await capture.InitializeAsync(new MediaCaptureInitializationSettings
        {
            SourceGroup = group,
            StreamingCaptureMode = StreamingCaptureMode.Video,
            MemoryPreference = MediaCaptureMemoryPreference.Cpu,
            SharingMode = MediaCaptureSharingMode.ExclusiveControl
        }).AsTask(ct);
        var source = capture.FrameSources.Values.Where(s => Color(s.Info))
            .OrderByDescending(s => s.Info.MediaStreamType == MediaStreamType.VideoPreview).First();
        reader = await capture.CreateFrameReaderAsync(source, MediaEncodingSubtypes.Bgra8).AsTask(ct);
        reader.AcquisitionMode = MediaFrameReaderAcquisitionMode.Realtime;
        if (await reader.StartAsync().AsTask(ct) != MediaFrameReaderStartStatus.Success)
            throw new InvalidOperationException("Cannot start frame reader");
    }

    public LiveFrame? Latest()
    {
        using var frame = reader!.TryAcquireLatestFrame();
        using var bitmap = frame?.VideoMediaFrame?.SoftwareBitmap;
        if (bitmap == null) return null;
        var timestamp = DateTimeOffset.UtcNow;
        int w = bitmap.PixelWidth, h = bitmap.PixelHeight;
        using var input = new SKBitmap(w, h, SKColorType.Bgra8888, SKAlphaType.Opaque);
        if (pixels.Length != input.ByteCount) pixels = new byte[input.ByteCount];
        bitmap.CopyToBuffer(pixels.AsBuffer());
        pixels.AsSpan().CopyTo(input.GetPixelSpan());

        // Center crop to 3:2 without stretching or mirroring the saved JPEG.
        using var output = new SKBitmap(960, 640);
        using var canvas = new SKCanvas(output);
        float scale = Math.Max(960f / w, 640f / h);
        canvas.Translate((960 - w * scale) / 2, (640 - h * scale) / 2);
        canvas.Scale(scale);
        using var image = SKImage.FromBitmap(input);
        canvas.DrawImage(image, 0, 0, new SKSamplingOptions(SKFilterMode.Linear));
        using var jpeg = output.Encode(SKEncodedImageFormat.Jpeg, 92);
        return new(jpeg.ToArray(), timestamp);
    }

    public async Task<byte[]> PhotoAsync(CancellationToken ct)
    {
        using var stream = new InMemoryRandomAccessStream();
        await capture.CapturePhotoToStreamAsync(ImageEncodingProperties.CreateJpeg(), stream).AsTask(ct);
        stream.Seek(0);
        var bytes = new byte[checked((int)stream.Size)];
        using var input = stream.AsStreamForRead();
        await input.ReadExactlyAsync(bytes, ct);
        if (bytes is not [0xff, 0xd8, .., 0xff, 0xd9]) throw new InvalidDataException("Incomplete photo");
        return bytes;
    }

    public async ValueTask DisposeAsync()
    {
        capture.Failed -= OnFailed;
        try
        {
            if (reader != null) await reader.StopAsync();
        }
        finally
        {
            try { reader?.Dispose(); }
            finally { capture.Dispose(); }
        }
    }
}
#endif
