using System.Runtime.CompilerServices;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Devices.Fallback;

public sealed class HotFolderDriver(string hotFolder) : IDeviceDriver
{
    public string Id => "hotfolder";
    public DeviceRole Role => DeviceRole.Camera;
    public int HalVersion => 1;
    private readonly DeviceDescriptor descriptor = new(DeviceRole.Camera, "hotfolder", "Camera (hot folder)",
        null, null, new Dictionary<string, string> { ["path"] = Path.GetFullPath(hotFolder) });

    public async IAsyncEnumerable<Discovered> DiscoverAsync([EnumeratorCancellation] CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        yield return new(descriptor, new(descriptor.Model, null, null, null));
    }

    public async ValueTask<IDevice> OpenAsync(Binding b, CancellationToken ct)
    {
        if (b.Role != Role || b.DriverId != Id) throw new ArgumentException("Binding mismatch");
        var camera = new Camera(descriptor);
        await camera.ProbeAsync(ct);
        return camera;
    }

    private sealed class Camera(DeviceDescriptor descriptor) : FallbackCamera(descriptor, false)
    {
        private string Folder => Descriptor.Facts["path"];

        public override Task<DeviceHealth> ProbeAsync(CancellationToken ct)
        {
            Check(ct);
            if (File.Exists(Folder)) return Task.FromResult(Report(HealthState.Faulted, "hotfolder"));
            if (!Directory.Exists(Folder)) return Task.FromResult(Report(HealthState.Missing, "hotfolder"));
            try
            {
                // Exclusive, non-JPEG and removed on close. Never create a missing tether destination.
                using (new FileStream(Path.Combine(Folder, Path.GetRandomFileName()), FileMode.CreateNew,
                    FileAccess.Write, FileShare.None, 1, FileOptions.DeleteOnClose)) { }
                return Task.FromResult(Report(HealthState.Ok));
            }
            catch (Exception e) when (e is IOException or UnauthorizedAccessException)
            {
                return Task.FromResult(Report(e is DirectoryNotFoundException ? HealthState.Missing : HealthState.Faulted,
                    "hotfolder", e.GetType().Name));
            }
        }

        public override Task<CaptureOutcome> CaptureAsync(CaptureRequest req, CancellationToken ct)
        {
            Check(ct);
            if (Health.State == HealthState.Ok && !Directory.Exists(Folder)) Report(HealthState.Missing, "hotfolder");
            return Task.FromResult<CaptureOutcome>(Health.State == HealthState.Ok
                ? new CaptureOutcome.Waiting(Descriptor.DriverId) : new CaptureOutcome.Refused("hotfolder"));
        }
    }
}
