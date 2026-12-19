using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Devices.Fallback;

internal abstract class FallbackCamera(DeviceDescriptor descriptor, bool remote) : ICamera
{
    public DeviceDescriptor Descriptor => descriptor;
    public CameraCapabilities Capabilities { get; } = new(false, null, remote, !remote, false);
    public DeviceHealth Health { get; private set; } = new(HealthState.Missing, null, null, DateTimeOffset.UtcNow);
    public event Action<DeviceHealth>? HealthChanged;

    protected DeviceHealth Report(HealthState state, string? code = null, string? detail = null)
    {
        if (Health.State == state && Health.Code == code && Health.Detail == detail) return Health;
        Health = new(state, code, detail, DateTimeOffset.UtcNow);
        HealthChanged?.Invoke(Health);
        return Health;
    }

    protected void Check(CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        ObjectDisposedException.ThrowIf(Health.State == HealthState.Disabled, this);
    }

    public IAsyncEnumerable<LiveFrame> LiveViewAsync(CancellationToken ct) => throw new NotSupportedException();
    public abstract Task<DeviceHealth> ProbeAsync(CancellationToken ct);
    public abstract Task<CaptureOutcome> CaptureAsync(CaptureRequest req, CancellationToken ct);
    public virtual ValueTask DisposeAsync()
    {
        Report(HealthState.Disabled);
        return ValueTask.CompletedTask;
    }
}
