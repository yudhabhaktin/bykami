using System.Net.Sockets;
using System.Runtime.CompilerServices;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Devices.Fallback;

public sealed class DigiCamControlDriver(Func<Uri, CancellationToken, Task<bool>>? probe = null,
    HttpMessageHandler? handler = null, string? url = null) : IDeviceDriver
{
    public const string DefaultUrl = "http://127.0.0.1:5513/?slc=capturenoaf";
    public string Id => "digicamcontrol";
    public DeviceRole Role => DeviceRole.Camera;
    public int HalVersion => 1;
    private readonly DeviceDescriptor descriptor = new(DeviceRole.Camera, "digicamcontrol", "digiCamControl",
        null, null, new Dictionary<string, string>());

    private static Uri Parse(string value) =>
        Uri.TryCreate(value, UriKind.Absolute, out var uri) && uri.Scheme is "http" or "https" && uri.Host.Length > 0
            ? uri : throw new ArgumentException("Invalid HTTP shutter URL");

    private async Task<bool> Reachable(Uri address, CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(ct);
        timeout.CancelAfter(TimeSpan.FromSeconds(2));
        try
        {
            if (probe != null) return await probe(address, timeout.Token);
            using var tcp = new TcpClient();
            await tcp.ConnectAsync(address.IdnHost, address.Port, timeout.Token);
            return true;
        }
        catch (OperationCanceledException) when (!ct.IsCancellationRequested) { return false; }
        catch (Exception e) when (e is SocketException or IOException or TimeoutException) { return false; }
    }

    public async IAsyncEnumerable<Discovered> DiscoverAsync([EnumeratorCancellation] CancellationToken ct)
    {
        if (await Reachable(Parse(url ?? DefaultUrl), ct))
            yield return new(descriptor, new(descriptor.Model, null, null, null));
    }

    public ValueTask<IDevice> OpenAsync(Binding b, CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        if (b.Role != Role || b.DriverId != Id) throw new ArgumentException("Binding mismatch");
        var address = Parse(b.Settings["url"]?.GetValue<string>() ?? url ?? DefaultUrl);
        var model = b.Settings["model"]?.GetValue<string>() ?? descriptor.Model;
        var client = handler == null ? new HttpClient(new HttpClientHandler { AllowAutoRedirect = false })
            : new HttpClient(handler, disposeHandler: false);
        client.Timeout = TimeSpan.FromSeconds(10);
        return ValueTask.FromResult<IDevice>(new Camera(descriptor with { Model = model }, address, client, Reachable));
    }

    private sealed class Camera(DeviceDescriptor descriptor, Uri address, HttpClient client,
        Func<Uri, CancellationToken, Task<bool>> reachable) : FallbackCamera(descriptor, true)
    {
        public override async Task<DeviceHealth> ProbeAsync(CancellationToken ct)
        {
            Check(ct);
            return await reachable(address, ct) ? Report(HealthState.Ok) : Report(HealthState.Faulted, "unreachable");
        }

        public override async Task<CaptureOutcome> CaptureAsync(CaptureRequest req, CancellationToken ct)
        {
            Check(ct);
            string detail;
            try
            {
                using var response = await client.GetAsync(address, HttpCompletionOption.ResponseHeadersRead, ct);
                if (response.IsSuccessStatusCode)
                {
                    Report(HealthState.Ok);
                    return new CaptureOutcome.Waiting(Descriptor.DriverId);
                }
                detail = $"HTTP {(int)response.StatusCode}";
            }
            catch (OperationCanceledException) when (!ct.IsCancellationRequested) { detail = "timeout"; }
            catch (Exception e) when (e is HttpRequestException or IOException or SocketException or TimeoutException)
            {
                detail = e.Message;
            }
            Report(HealthState.Faulted, "trigger", detail);
            return new CaptureOutcome.Failed("trigger", detail);
        }

        public override ValueTask DisposeAsync()
        {
            client.Dispose();
            return base.DisposeAsync();
        }
    }
}
