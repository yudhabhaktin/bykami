using System.Runtime.CompilerServices;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Devices.Sim;

public abstract class SimDriver(DeviceRole role, string id) : IDeviceDriver
{
    public int HalVersion => 1;
    public DeviceRole Role => role;
    public string Id => id;
    protected DeviceDescriptor Descriptor { get; } = new(role, id, id, null, null, new Dictionary<string, string>());

    public async IAsyncEnumerable<Discovered> DiscoverAsync([EnumeratorCancellation] CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        yield return new(Descriptor, new(id, null, null, role == DeviceRole.Printer ? id : null));
    }

    public ValueTask<IDevice> OpenAsync(Binding b, CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        if (b.DriverId != Id || b.Role != Role || b.Match.Model != null && b.Match.Model != Id ||
            b.Match.Serial != null || b.Match.Port != null ||
            b.Match.Queue != null && (Role != DeviceRole.Printer || b.Match.Queue != Id))
            throw new ArgumentException("Binding mismatch");
        return ValueTask.FromResult(Create(b.Settings));
    }

    protected abstract IDevice Create(JsonObject settings);
}

public sealed class CameraDriver(string hotFolder) : SimDriver(DeviceRole.Camera, "sim-camera")
{
    protected override IDevice Create(JsonObject settings) => new Camera(Descriptor, hotFolder,
        settings["fps"]?.GetValue<int>() ?? 20, settings["latencyMs"]?.GetValue<int>() ?? 0,
        settings["failureRate"]?.GetValue<double>() ?? 0, settings["disconnectAfter"]?.GetValue<int>());
}

public sealed class PrinterDriver(string root, TimeProvider? clock = null) : SimDriver(DeviceRole.Printer, "sim-printer")
{
    protected override IDevice Create(JsonObject settings) => new Printer(Descriptor, Path.Combine(root, "sim-prints"),
        clock ?? TimeProvider.System, settings["speedFactor"]?.GetValue<double>() ?? 1,
        settings["paperOutAfter"]?.GetValue<int>(), settings["media"]?.GetValue<int>(),
        settings["stall"]?.GetValue<bool>() ?? false, settings["stallMs"]?.GetValue<int>() ?? 0);
}

internal abstract class Device(DeviceDescriptor descriptor) : IDevice
{
    public DeviceDescriptor Descriptor => descriptor;
    public DeviceHealth Health { get; private set; } = new(HealthState.Ok, null, null, DateTimeOffset.UtcNow);
    public event Action<DeviceHealth>? HealthChanged;
    protected void Report(HealthState state, string? code)
    {
        if (Health.State == state && Health.Code == code) return;
        Health = new(state, code, null, DateTimeOffset.UtcNow);
        HealthChanged?.Invoke(Health);
    }

    protected void Check(CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        ObjectDisposedException.ThrowIf(Health.State == HealthState.Disabled, this);
    }

    public Task<DeviceHealth> ProbeAsync(CancellationToken ct)
    {
        Check(ct);
        return Task.FromResult(Health);
    }

    public ValueTask DisposeAsync()
    {
        Report(HealthState.Disabled, null);
        return ValueTask.CompletedTask;
    }
}
