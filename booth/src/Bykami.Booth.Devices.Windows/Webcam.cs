using System.Runtime.CompilerServices;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Devices.Windows;

internal sealed record WebcamInfo(string Id, string Name, Func<IWebcamSource> Create)
{
    public DeviceDescriptor Descriptor { get; } = new(DeviceRole.Camera, "webcam-mf", Name, Id, null,
        new Dictionary<string, string> { ["device_id"] = Id });

    public static WebcamInfo? Select(IEnumerable<WebcamInfo> devices, string? id, string? hint)
    {
        if (!string.IsNullOrWhiteSpace(id))
            return devices.FirstOrDefault(d => d.Id.Equals(id, StringComparison.OrdinalIgnoreCase));
        if (!string.IsNullOrWhiteSpace(hint))
            return devices.FirstOrDefault(d => d.Name.Contains(hint, StringComparison.OrdinalIgnoreCase));
        return devices.FirstOrDefault();
    }
}

internal interface IWebcamSource : IAsyncDisposable
{
    event Action<Exception>? Failed;
    Task StartAsync(CancellationToken ct);
    LiveFrame? Latest();
    Task<byte[]> PhotoAsync(CancellationToken ct);
}

public sealed class WebcamDriver(string hot) : IDeviceDriver
{
    public string Id => "webcam-mf";
    public DeviceRole Role => DeviceRole.Camera;
    public int HalVersion => 1;

    internal Func<CancellationToken, Task<WebcamInfo[]>> Find { get; init; } = ct =>
    {
#if WINDOWS
        if (OperatingSystem.IsWindows()) return MediaCaptureSource.FindAsync(ct);
#endif
        return Task.FromResult<WebcamInfo[]>([]);
    };

    public async IAsyncEnumerable<Discovered> DiscoverAsync([EnumeratorCancellation] CancellationToken ct)
    {
        WebcamInfo[] devices;
        try { devices = await Find(ct); }
        catch (Exception) when (!ct.IsCancellationRequested) { yield break; }
        foreach (var d in devices)
            yield return new(d.Descriptor, new(d.Name, d.Id, null, null));
    }

    public async ValueTask<IDevice> OpenAsync(Binding b, CancellationToken ct)
    {
        if (b.Role != Role || b.DriverId != Id) throw new ArgumentException(nameof(b));
        var camera = new Webcam(hot, b.Settings["device_id"]?.ToString() ?? b.Match.Serial,
            b.Settings["name_hint"]?.ToString(), Find);
        try { await camera.ProbeAsync(ct); }
        catch { await camera.DisposeAsync(); throw; }
        return camera;
    }
}

internal static class WebcamFile
{
    public static async Task<CaptureOutcome> PublishAsync(string hot, ReadOnlyMemory<byte> jpeg, CancellationToken ct)
    {
        string name = $"webcam-{Guid.NewGuid():N}.jpg";
        string path = Path.Combine(hot, name);
        try
        {
            Directory.CreateDirectory(hot);
            await File.WriteAllBytesAsync(path + ".part", jpeg, ct);
            ct.ThrowIfCancellationRequested();
            File.Move(path + ".part", path);
            return new CaptureOutcome.Accepted(name, "webcam-mf");
        }
        catch (Exception e) when (e is IOException or UnauthorizedAccessException)
        {
            return new CaptureOutcome.Failed("capture", "Cannot write webcam JPEG");
        }
        finally
        {
            try { File.Delete(path + ".part"); }
            catch (IOException) { }
            catch (UnauthorizedAccessException) { }
        }
    }
}

internal sealed class Webcam(string hot, string? id, string? hint,
    Func<CancellationToken, Task<WebcamInfo[]>> find) : ICamera
{
    public DeviceDescriptor Descriptor { get; private set; } = new(DeviceRole.Camera, "webcam-mf",
        hint ?? "Webcam", id, null, new Dictionary<string, string>());
    public CameraCapabilities Capabilities { get; } = new(true, (960, 640), true, false, true);
    public DeviceHealth Health => health;
    volatile DeviceHealth health = new(HealthState.Missing, "missing", "No camera", DateTimeOffset.UtcNow);
    public event Action<DeviceHealth>? HealthChanged;

    readonly SemaphoreSlim lifecycle = new(1);
    readonly object frames = new();
    IWebcamSource? source;
    LiveFrame? latest;
    int reading;
    volatile bool disposed;
    DateTimeOffset retryAfter;

    DeviceHealth Report(string? code)
    {
        if (Health.Code == code) return Health;
        var state = code switch { null => HealthState.Ok, "missing" => HealthState.Missing, _ => HealthState.Faulted };
        string? detail = code switch
        {
            null => null,
            "missing" => "Camera disconnected",
            "denied" => "Camera access denied",
            "busy" => "Camera in use",
            "init" => "Cannot start camera",
            _ => "Camera capture failed"
        };
        health = new(state, code, detail, DateTimeOffset.UtcNow);
        HealthChanged?.Invoke(Health);
        return Health;
    }

    static string Code(Exception e, string fallback) => (uint)e.HResult switch
    {
        0x80070005 => "denied",
        0x80070020 or 0x800700AA or 0xC00D3EA3 => "busy",
        0x8007048F or 0x80070490 or 0xC00D3EA2 => "missing",
        _ => fallback
    };

    void Failed(Exception e) => Report(Code(e, "capture"));

    public async Task<DeviceHealth> ProbeAsync(CancellationToken ct)
    {
        await lifecycle.WaitAsync(ct);
        try
        {
            if (disposed) return Health;
            var device = WebcamInfo.Select(await find(ct), Descriptor.Serial ?? id, hint);
            if (device == null)
            {
                await CloseAsync();
                return Report("missing");
            }
            if (source != null && Health.State == HealthState.Ok) return Health;
            if (DateTimeOffset.UtcNow < retryAfter) return Health;
            await CloseAsync();
            Descriptor = device.Descriptor;
            source = device.Create();
            source.Failed += Failed;
            await source.StartAsync(ct);
            retryAfter = default;
            return Report(null);
        }
        catch (Exception e)
        {
            await CloseAsync();
            ct.ThrowIfCancellationRequested();
            retryAfter = DateTimeOffset.UtcNow.AddSeconds(2);
            return Report(Code(e, "init"));
        }
        finally { lifecycle.Release(); }
    }

    LiveFrame? Read(bool allowCached = false)
    {
        lock (frames)
        {
            if (Health.State != HealthState.Ok) return null;
            var frame = source?.Latest();
            if (frame != null) latest = frame;
            return frame ?? (allowCached ? latest : null);
        }
    }

    public async IAsyncEnumerable<LiveFrame> LiveViewAsync([EnumeratorCancellation] CancellationToken ct)
    {
        if (Interlocked.Exchange(ref reading, 1) != 0) throw new InvalidOperationException("Preview already active");
        try
        {
            // Acquire only on demand. Missed ticks coalesce and the reader drops superseded frames.
            using var timer = new PeriodicTimer(TimeSpan.FromMilliseconds(34));
            while (await timer.WaitForNextTickAsync(ct).ConfigureAwait(false))
            {
                if (disposed) yield break;
                LiveFrame? frame;
                try { frame = Read(); }
                catch (Exception e) { Failed(e); continue; }
                if (frame != null) yield return frame;
            }
        }
        finally
        {
            lock (frames) latest = null;
            Volatile.Write(ref reading, 0);
        }
    }

    public async Task<CaptureOutcome> CaptureAsync(CaptureRequest req, CancellationToken ct)
    {
        if (!await lifecycle.WaitAsync(0, ct)) return new CaptureOutcome.Refused("busy");
        try
        {
            if (source == null || Health.State != HealthState.Ok)
                return new CaptureOutcome.Refused(Health.Code ?? "missing");
            ReadOnlyMemory<byte> jpeg;
            try { jpeg = await source.PhotoAsync(ct); }
            catch (Exception e) when (!ct.IsCancellationRequested && Code(e, "capture") == "capture")
            {
                // Never reuse a previous session's preview when the reader stalls.
                var frame = Read(allowCached: true);
                if (frame == null || DateTimeOffset.UtcNow - frame.Timestamp > TimeSpan.FromSeconds(1)) throw;
                jpeg = frame.Jpeg;
            }
            if (Health.State != HealthState.Ok) return new CaptureOutcome.Refused(Health.Code!);
            var result = await WebcamFile.PublishAsync(hot, jpeg, ct);
            if (result is CaptureOutcome.Failed failure) Report(failure.Code);
            return result;
        }
        catch (Exception e)
        {
            ct.ThrowIfCancellationRequested();
            var health = Report(Code(e, "capture"));
            return new CaptureOutcome.Failed(health.Code!, health.Detail!);
        }
        finally { lifecycle.Release(); }
    }

    async ValueTask CloseAsync()
    {
        IWebcamSource? old;
        lock (frames)
        {
            old = source;
            source = null;
            latest = null;
        }
        if (old == null) return;
        old.Failed -= Failed;
        try { await old.DisposeAsync(); }
        catch (Exception) { /* The device may already have gone away. */ }
    }

    public async ValueTask DisposeAsync()
    {
        await lifecycle.WaitAsync();
        try { disposed = true; await CloseAsync(); Report("missing"); }
        finally { lifecycle.Release(); }
    }
}
