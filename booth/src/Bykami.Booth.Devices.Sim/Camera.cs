using System.Runtime.CompilerServices;
using System.Security.Cryptography;
using System.Text;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Imaging;
using SkiaSharp;

namespace Bykami.Booth.Devices.Sim;

public interface ISimCamera
{
    void Disconnect(bool missing);
}

internal sealed class Camera(DeviceDescriptor descriptor, string hot, int fps, int latency, double failureRate,
    int? disconnectAfter) : Device(descriptor), ICamera, ISimCamera
{
    public void Disconnect(bool missing) =>
        Report(missing ? HealthState.Missing : HealthState.Ok, missing ? "disconnected" : null);

    private int captures;
    public CameraCapabilities Capabilities { get; } = new(true, (960, 640), true, false, true);

    private static SKBitmap Card(int width, int frame, string session)
    {
        var bitmap = new SKBitmap(width, width * 2 / 3);
        using var canvas = new SKCanvas(bitmap);
        canvas.Scale(width / 960f);
        using var paint = new SKPaint { IsAntialias = true };
        string[] colors = ["#f6efe3", "#f3c9c3", "#e7b23f", "#be3a31", "#1e7a55", "#1a1a1a"];
        for (int i = 0; i < colors.Length; i++)
        {
            paint.Color = SKColor.Parse(colors[i]);
            canvas.DrawRect(i * 160, 0, 160, 640, paint);
        }
        paint.Color = SKColors.White;
        canvas.DrawCircle(480 + 240 * MathF.Sin(frame / 10f), 300, 144, paint);
        paint.Color = SKColors.Black;
        canvas.DrawCircle(480 + 240 * MathF.Sin(frame / 10f), 300, 100, paint);
        // Preserve deterministic content per session/take without printing session identifiers.
        var code = SHA256.HashData(Encoding.UTF8.GetBytes($"{session}/{frame}"));
        for (int i = 0; i < code.Length; i++)
        {
            paint.Color = new SKColor(code[i], code[i], code[i]);
            canvas.DrawRect(i * 30, 580, 30, 60, paint);
        }
        return bitmap;
    }

    public async Task<CaptureOutcome> CaptureAsync(CaptureRequest req, CancellationToken ct)
    {
        Check(ct);
        await Task.Delay(latency, ct).ConfigureAwait(false);
        Check(ct);
        if (Health.State == HealthState.Missing || captures >= disconnectAfter)
        {
            Report(HealthState.Missing, "disconnected");
            return new CaptureOutcome.Refused("disconnected");
        }
        if (Random.Shared.NextDouble() < failureRate)
        {
            Report(HealthState.Faulted, "capture");
            return new CaptureOutcome.Failed("capture", "Simulated failure");
        }
        var name = $"sim-{Guid.NewGuid():N}.jpg";
        try
        {
            using var card = Card(2880, ++captures, req.SessionId);
            ImagingFiles.Jpeg(card, Path.Combine(hot, name), 95);
            Report(HealthState.Ok, null);
            return new CaptureOutcome.Accepted(name, Descriptor.DriverId);
        }
        catch (Exception e) when (e is IOException or UnauthorizedAccessException)
        {
            Report(HealthState.Faulted, "write");
            return new CaptureOutcome.Failed("write", e.GetType().Name);
        }
    }

    public async IAsyncEnumerable<LiveFrame> LiveViewAsync([EnumeratorCancellation] CancellationToken ct)
    {
        int frame = 0;
        using var timer = new PeriodicTimer(TimeSpan.FromSeconds(1d / fps));
        while (await timer.WaitForNextTickAsync(ct).ConfigureAwait(false))
        {
            Check(ct);
            if (Health.State == HealthState.Missing) yield break;
            using var card = Card(960, frame++, "");
            using var jpeg = card.Encode(SKEncodedImageFormat.Jpeg, 85);
            yield return new(jpeg.ToArray(), DateTimeOffset.UtcNow);
        }
    }
}
