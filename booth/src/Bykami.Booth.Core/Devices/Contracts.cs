using System.Text.Json.Nodes;
namespace Bykami.Booth.Core.Devices;

public enum DeviceRole { Camera, Trigger, Printer, PaymentTerminal, Scanner }   // last two: extension points only
public enum HealthState { Ok, Degraded, Faulted, Missing, Disabled }
public sealed record DeviceHealth(HealthState State, string? Code, string? Detail, DateTimeOffset Since);
public sealed record DeviceDescriptor(DeviceRole Role, string DriverId, string Model, string? Serial,
                                      string? Port, IReadOnlyDictionary<string, string> Facts); // firmware, driver ver…

public interface IDevice : IAsyncDisposable
{
    DeviceDescriptor Descriptor { get; }
    DeviceHealth Health { get; }
    event Action<DeviceHealth>? HealthChanged;
    Task<DeviceHealth> ProbeAsync(CancellationToken ct);              // cheap, idempotent, safe when idle
}

public sealed record CameraCapabilities(bool LiveView, (int W, int H)? LiveViewSize, bool RemoteTrigger,
                                        bool NeedsExternalTrigger, bool Motion);
public interface ICamera : IDevice
{
    CameraCapabilities Capabilities { get; }
    IAsyncEnumerable<LiveFrame> LiveViewAsync(CancellationToken ct);  // NotSupportedException if !LiveView
    Task<CaptureOutcome> CaptureAsync(CaptureRequest req, CancellationToken ct);
    // Accepted(expectedFileName, source)  — file will appear in hot\ ; ingest stays the single path
    // Waiting(source) — next landed photo in this session, filename unknown
    // Refused(reason) | Failed(code, detail)
}
public interface IShutterTrigger : IDevice { Task FireAsync(CancellationToken ct); }

public enum StripMode { DriverPairs2x6, App4x6TwoUp }
public sealed record PrinterCapabilities(IReadOnlySet<Layout> Layouts, bool Cut, StripMode Strip, int Dpi,
                                         IReadOnlyDictionary<Layout, TimeSpan> PerSheet,
                                         bool ReportsJobState, bool ReportsMedia);
public interface IPrinter : IDevice
{
    PrinterCapabilities Capabilities { get; }
    Task<SpoolTicket> SubmitAsync(PrintRequest req, CancellationToken ct);   // ticket = queue + spool job id
    Task<PrintProgress> PollAsync(SpoolTicket t, CancellationToken ct);      // Queued|Printing|Stalled(why)|Done|Failed(why)|Gone
    Task CancelAsync(SpoolTicket t, CancellationToken ct);
    Task<MediaReading?> ReadMediaAsync(CancellationToken ct);                // null = unknowable (spooler)
}

public interface IPaymentProvider
{            // not a device, same binding mechanism
    string Id { get; }                         // "qris-cloud" | "staff-unlock" | "sim"
    Task<Charge> CreateAsync(ChargeRequest r, CancellationToken ct);
    Task<ChargeState> StatusAsync(string paymentId, CancellationToken ct);
    Task CancelAsync(string paymentId, CancellationToken ct);
}

public interface IDeviceDriver
{
    string Id { get; }
    DeviceRole Role { get; }
    int HalVersion { get; }
    IAsyncEnumerable<Discovered> DiscoverAsync(CancellationToken ct);   // what is plugged in that I could bind
    ValueTask<IDevice> OpenAsync(Binding b, CancellationToken ct);
}
public sealed record Binding(DeviceRole Role, string DriverId, DeviceMatch Match, JsonObject Settings);
public sealed record DeviceMatch(string? Model, string? Serial, string? Port, string? Queue);

public sealed record LiveFrame(ReadOnlyMemory<byte> Jpeg, DateTimeOffset Timestamp);
public sealed record CaptureRequest(string SessionId);
public abstract record CaptureOutcome
{
    public sealed record Accepted(string ExpectedFileName, string Source) : CaptureOutcome;
    public sealed record Waiting(string Source) : CaptureOutcome;
    public sealed record Refused(string Reason) : CaptureOutcome;
    public sealed record Failed(string Code, string Detail) : CaptureOutcome;
}
public enum Layout { FourR, Strip2x6, SixByEight }
public sealed record PrintRequest(string SheetPath, Layout Layout, int Copies, bool Cut);
public sealed record SpoolTicket(string Queue, int JobId);
public enum PrintState { Queued, Printing, Stalled, Done, Failed, Gone }
public sealed record PrintProgress(PrintState State, string? Reason = null);
public sealed record MediaReading(int Remaining);
public sealed record Discovered(DeviceDescriptor Descriptor, DeviceMatch Match);
public sealed record ChargeRequest(string PaymentId, int AmountIdr, DateTimeOffset ExpiresAt);
public sealed record Charge(string ExternalId, string QrPayload);
public enum ChargeState { Pending, Settled, Expired, Failed }
