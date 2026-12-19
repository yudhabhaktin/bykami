using Bykami.Booth.Core;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Devices.Sim;

internal sealed class Printer(DeviceDescriptor descriptor, string folder, TimeProvider clock, double speed,
    int? paperOutAfter, int? media, bool stall, int stallMs) : Device(descriptor), IPrinter
{
    private sealed record Job(int Sheets, DateTimeOffset Start, DateTimeOffset End)
    {
        public PrintProgress? Result { get; set; }
    }

    private readonly Dictionary<SpoolTicket, Job> jobs = [];
    private int used;
    private static readonly Layout[] Layouts = Enum.GetValues<Layout>();
    public PrinterCapabilities Capabilities { get; } = new(Layouts.ToHashSet(), true, StripMode.DriverPairs2x6, 300,
        Layouts.ToDictionary(l => l, l => TimeSpan.FromMilliseconds(PrintSpec.For(l).Milliseconds / speed)),
        true, media != null);

    public Task<SpoolTicket> SubmitAsync(PrintRequest req, CancellationToken ct)
    {
        Check(ct);
        ArgumentOutOfRangeException.ThrowIfNegativeOrZero(req.Copies);
        var spec = PrintSpec.For(req.Layout);
        var ticket = new SpoolTicket(Descriptor.DriverId, jobs.Count + 1);
        Directory.CreateDirectory(folder);
        File.Copy(req.SheetPath, Path.Combine(folder, $"{Guid.NewGuid():N}.jpg"));
        var start = clock.GetUtcNow().AddMilliseconds(stallMs);
        var duration = Capabilities.PerSheet[req.Layout] * spec.Fed(req.Copies) * spec.PerSheet;
        jobs.Add(ticket, new(spec.Sheets(req.Copies), start, start + duration));
        return Task.FromResult(ticket);
    }

    public Task<PrintProgress> PollAsync(SpoolTicket t, CancellationToken ct)
    {
        Check(ct);
        if (!jobs.TryGetValue(t, out var job)) return Task.FromResult(new PrintProgress(PrintState.Gone));
        if (job.Result != null) return Task.FromResult(job.Result);
        var now = clock.GetUtcNow();
        string? reason = used + job.Sheets > paperOutAfter || used + job.Sheets > media ? "paper_out" :
            stall || now < job.Start ? "stall" : null;
        Report(reason == null ? HealthState.Ok : HealthState.Degraded, reason);
        if (reason != null) return Task.FromResult(new PrintProgress(PrintState.Stalled, reason));
        if (now < job.End) return Task.FromResult(new PrintProgress(PrintState.Printing));
        used += job.Sheets;
        job.Result = new(PrintState.Done);
        return Task.FromResult(job.Result);
    }

    public Task CancelAsync(SpoolTicket t, CancellationToken ct)
    {
        Check(ct);
        if (jobs.TryGetValue(t, out var job)) job.Result ??= new(PrintState.Failed, "cancelled");
        return Task.CompletedTask;
    }

    public Task<MediaReading?> ReadMediaAsync(CancellationToken ct)
    {
        Check(ct);
        return Task.FromResult(media is int stock ? new MediaReading(stock - used) : null);
    }
}
