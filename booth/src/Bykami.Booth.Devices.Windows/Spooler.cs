using System.ComponentModel;
using System.Runtime.CompilerServices;
using System.Runtime.InteropServices;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Devices;
using SkiaSharp;
using static Bykami.Booth.Devices.Windows.Native;

namespace Bykami.Booth.Devices.Windows;

public sealed class SpoolerDriver : IDeviceDriver
{
    public string Id => "spooler";
    public DeviceRole Role => DeviceRole.Printer;
    public int HalVersion => 1;
    public SpoolerDriver() => VerifyLayouts();

    public async IAsyncEnumerable<Discovered> DiscoverAsync([EnumeratorCancellation] CancellationToken ct)
    {
        if (!OperatingSystem.IsWindows()) yield break;
        int count = 0;
        var queues = await Task.Run(() => Read(
            (nint p, int n, out int needed) => EnumPrinters(2 | 4, 0, 2, p, n, out needed, out count),
            buffer => Enumerable.Range(0, count).Select(i =>
            {
                var info = Marshal.PtrToStructure<PrinterInfo2>(buffer + i * Marshal.SizeOf<PrinterInfo2>());
                string name = Marshal.PtrToStringUni(info.Name)!;
                string model = Marshal.PtrToStringUni(info.Driver) ?? "";
                string? port = Marshal.PtrToStringUni(info.Port);
                return new Discovered(new(Role, Id, model, null, port, new Dictionary<string,string>
                    { ["queue"] = name, ["driver"] = model }), new(model, null, port, name));
            }).ToArray()), ct);
        foreach (var q in queues) { ct.ThrowIfCancellationRequested(); yield return q; }
    }

    public async ValueTask<IDevice> OpenAsync(Binding b, CancellationToken ct)
    {
        if (b.Role != Role || b.DriverId != Id) throw new ArgumentException(nameof(b));
        var device = new Spooler(b);
        await device.ProbeAsync(ct);
        return device;
    }
}

internal sealed class Spooler(Binding binding) : IPrinter
{
    readonly string standard = binding.Settings["queue"]?.ToString() ?? binding.Match.Queue ?? "";
    readonly string cut = binding.Settings["cut_queue"]?.ToString() ?? "";
    static readonly Layout[] Layouts = Enum.GetValues<Layout>();
    public DeviceDescriptor Descriptor { get; } = new(DeviceRole.Printer, "spooler", binding.Match.Model ?? "DS-RX1HS",
        null, binding.Match.Port, binding.Settings.ToDictionary(p => p.Key, p => p.Value?.ToString() ?? ""));
    public PrinterCapabilities Capabilities { get; } = new(Layouts.ToHashSet(), true,
        binding.Settings["strip_mode"]?.ToString() == nameof(StripMode.DriverPairs2x6)
            ? StripMode.DriverPairs2x6 : StripMode.App4x6TwoUp, 300,
        Layouts.ToDictionary(l => l, l => TimeSpan.FromMilliseconds(PrintSpec.For(l).Milliseconds)), true, false);

    public DeviceHealth Health { get; private set; } = new(HealthState.Missing, null, null, DateTimeOffset.UtcNow);
    public event Action<DeviceHealth>? HealthChanged;
    DeviceHealth Report(HealthState state, string? code, string detail)
    {
        if (Health.State != state || Health.Code != code || Health.Detail != detail)
        {
            Health = new(state, code, detail, DateTimeOffset.UtcNow);
            HealthChanged?.Invoke(Health);
        }
        return Health;
    }

    internal static PrintSpec Page(Layout layout, StripMode mode) =>
        PrintSpec.For(layout == Layout.Strip2x6 && mode == StripMode.App4x6TwoUp ? Layout.FourR : layout);

    internal static string? Attention(int job, int printer) =>
        (job & 0x40) != 0 || (printer & 0x10) != 0 ? "paper_out" :
        (printer & 0x400000) != 0 ? "door_open" :
        (job & 0x20) != 0 || (printer & 0x80) != 0 ? "offline" :
        (printer & 8) != 0 ? "paper_jam" :
        (printer & 0x40000) != 0 ? "toner_out" :
        ((job | printer) & 1) != 0 ? "paused" :
        (job & 0x200) != 0 ? "blocked" :
        (job & 0x400) != 0 || (printer & 0x100000) != 0 ? "attention" :
        (printer & 0x104066) != 0 ? "printer_error" : null;

    internal static PrintProgress Map(int job, int printer, string? text = null)
    {
        if ((job & 0x80) != 0) return new(PrintState.Done);
        if ((job & 0x104) != 0) return new(PrintState.Failed, "cancelled");
        if (Attention(job, printer) is string reason) return new(PrintState.Stalled, reason);
        if ((job & 2) != 0) return new(PrintState.Failed, string.IsNullOrWhiteSpace(text) ? "job_error" : text);
        // COMPLETE means sent to the device. Only PRINTED proves completion on restart.
        return new((job & 0x1010) != 0 ? PrintState.Printing : PrintState.Queued);
    }

    static T WithQueue<T>(string queue, Func<nint,T> action)
    {
        if (string.IsNullOrWhiteSpace(queue) || queue.Contains('\0')) throw new IOException("Nama antrean kosong atau salah");
        if (!OpenPrinter(queue, out var handle, 0)) throw new Win32Exception();
        try { return action(handle); }
        finally { ClosePrinter(handle); }
    }

    static int Status(nint handle) => Read(
        (nint p, int n, out int needed) => GetPrinter(handle, 2, p, n, out needed), p =>
        {
            var info = Marshal.PtrToStructure<PrinterInfo2>(p);
            return info.Status | ((info.Attributes & 0x400) != 0 ? 0x80 : 0);
        });

    static T WithPage<T>(string queue, PrintSpec spec, Func<nint,string,T> action) =>
        WithQueue(queue, handle => Read(
            (nint p, int n, out int needed) => GetPrinter(handle, 8, p, n, out needed), p =>
            {
                // PRINTER_INFO_8 points at global Printing Defaults, including driver-private settings.
                nint mode = Marshal.ReadIntPtr(p);
                if (mode == 0) throw new IOException("Printing Defaults missing");
                nint dc = CreateDC("WINSPOOL", queue, 0, mode);
                if (dc == 0) throw new Win32Exception();
                try
                {
                    int w = GetDeviceCaps(dc, 110), h = GetDeviceCaps(dc, 111);
                    int dx = GetDeviceCaps(dc, 88), dy = GetDeviceCaps(dc, 90);
                    string size = w > 0 && h > 0 && dx > 0 && dy > 0 ? $"{(double)w/dx:F2} × {(double)h/dy:F2} in" : "unknown";
                    int status = Status(handle);
                    string detail = $"{size} (target {spec.Width/300} × {spec.Height/300} in), 0x{status:X} {Attention(0,status)}";
                    if (!spec.Fits(w,h,dx,dy) || Attention(0,status) != null) throw new IOException(detail);
                    if ((w <= 0 || h <= 0) && (GetDeviceCaps(dc,8) <= 0 || GetDeviceCaps(dc,10) <= 0))
                        throw new IOException("No printable area");
                    return action(dc, detail);
                }
                finally { DeleteDC(dc); }
            }));

    public Task<DeviceHealth> ProbeAsync(CancellationToken ct) => Task.Run(() =>
    {
        if (!OperatingSystem.IsWindows()) return Report(HealthState.Faulted, "platform", "Windows required");
        if (binding.Settings["strip_mode"]?.ToString() is not (null or "DriverPairs2x6" or "App4x6TwoUp"))
            return Report(HealthState.Faulted, "strip_mode", "Unknown strip_mode");
        var details = new List<string>();
        bool ok = !standard.Equals(cut, StringComparison.OrdinalIgnoreCase);
        if (!ok) details.Add("Pilih dua antrean berbeda");
        foreach (var (queue, layout) in new[] { (standard, Layout.FourR), (cut, Layout.Strip2x6) })
        {
            ct.ThrowIfCancellationRequested();
            try { details.Add($"{queue} · " + WithPage(queue, Page(layout, Capabilities.Strip), (_, size) => size)); }
            catch (Exception e) when (e is Win32Exception or IOException)
            {
                ok = false;
                details.Add($"{queue} · {e.Message}");
            }
        }
        return Report(ok ? HealthState.Ok : HealthState.Faulted, ok ? null : "queue", string.Join("\n", details));
    }, ct);

    public Task<SpoolTicket> SubmitAsync(PrintRequest req, CancellationToken ct) => Task.Run(() =>
    {
        if (Health.Code is "platform" or "strip_mode") throw new IOException(Health.Detail);
        ArgumentOutOfRangeException.ThrowIfNegativeOrZero(req.Copies);
        string queue = PrintSpec.QueueFor(req.Cut, standard, cut);
        if (standard.Equals(cut, StringComparison.OrdinalIgnoreCase)) throw new IOException("Duplicate queues");
        using var image = SKBitmap.Decode(req.SheetPath) ?? throw new InvalidDataException("Invalid sheet");
        using var pixels = image.Copy(SKColorType.Bgra8888);
        var spec = Page(req.Layout, Capabilities.Strip);
        if (pixels.Width != spec.Width || pixels.Height != spec.Height) throw new InvalidDataException("Wrong sheet dimensions");
        try
        {
            return WithPage(queue, spec, (dc, _) =>
                new SpoolTicket(queue, Draw(dc, pixels, PrintSpec.For(req.Layout).Fed(req.Copies), ct)));
        }
        catch (Exception e) when (e is Win32Exception or IOException)
        {
            Report(HealthState.Faulted, "submit", $"{queue} · {e.Message}");
            throw;
        }
    }, ct);

    static int Draw(nint dc, SKBitmap pixels, int pages, CancellationToken ct)
    {
        int w = GetDeviceCaps(dc,110), h = GetDeviceCaps(dc,111);
        int x = -GetDeviceCaps(dc,112), y = -GetDeviceCaps(dc,113);
        if (w <= 0 || h <= 0) { w = GetDeviceCaps(dc,8); h = GetDeviceCaps(dc,10); x = y = 0; }
        var header = new BitmapHeader { Size = 40, Width = pixels.Width, Height = -pixels.Height, Planes = 1, Bits = 32 };
        var doc = new DocInfo { Size = Marshal.SizeOf<DocInfo>(), Name = "bykami " + Guid.NewGuid().ToString("N") };
        ct.ThrowIfCancellationRequested();
        int id = StartDoc(dc, ref doc);
        if (id <= 0) throw new Win32Exception();
        try
        {
            for (int i = 0; i < pages; i++)
            {
                ct.ThrowIfCancellationRequested();
                if (StartPage(dc) <= 0 || SetStretchBltMode(dc, 4) == 0 || !SetBrushOrgEx(dc,0,0,0) ||
                    StretchDIBits(dc,x,y,w,h,0,0,pixels.Width,pixels.Height,pixels.GetPixels(),ref header,0,0xcc0020) is 0 or -1 ||
                    EndPage(dc) <= 0) throw new Win32Exception();
            }
            ct.ThrowIfCancellationRequested();
            if (EndDoc(dc) <= 0) throw new Win32Exception();
            return id;
        }
        catch { AbortDoc(dc); throw; }
        finally { GC.KeepAlive(pixels); }
    }

    static PrintProgress Job(nint handle, int id)
    {
        (int Flags, string? Text, string? Document) job;
        try
        {
            job = Read((nint p, int n, out int needed) => GetJob(handle,id,1,p,n,out needed), p =>
            {
                var info = Marshal.PtrToStructure<JobInfo1>(p);
                return (info.Status, Marshal.PtrToStringUni(info.Text), Marshal.PtrToStringUni(info.Document));
            });
        }
        catch (Win32Exception e) when (e.NativeErrorCode is 87 or 1168) { return new(PrintState.Gone); }
        if (job.Document?.StartsWith("bykami ", StringComparison.Ordinal) != true)
            return new(PrintState.Gone, "different_document");
        System.Diagnostics.Trace.WriteLine($"Spool job {id} job=0x{job.Flags:X}");
        if ((job.Flags & 0x184) != 0) return Map(job.Flags, 0);
        int printer = Status(handle);
        System.Diagnostics.Trace.WriteLine($"Spool job {id} printer=0x{printer:X}");
        return Map(job.Flags, printer, job.Text);
    }

    public Task<PrintProgress> PollAsync(SpoolTicket t, CancellationToken ct) => Task.Run(() =>
    {
        try
        {
            var progress = WithQueue(t.Queue, h => Job(h,t.JobId));
            if (progress.State == PrintState.Stalled) Report(HealthState.Degraded, progress.Reason, $"{t.Queue} · {progress.Reason}");
            return progress;
        }
        catch (Win32Exception e)
        {
            Report(HealthState.Faulted, "poll", $"{t.Queue} · {e.Message}");
            return new PrintProgress(PrintState.Stalled, e.Message);
        }
    }, ct);

    public Task CancelAsync(SpoolTicket t, CancellationToken ct) => Task.Run(() => WithQueue(t.Queue, h =>
    {
        if (Job(h,t.JobId).State is not (PrintState.Gone or PrintState.Done) &&
            !SetJob(h,t.JobId,0,0,5)) throw new Win32Exception();
        return true;
    }), ct);

    public Task<MediaReading?> ReadMediaAsync(CancellationToken ct) => Task.FromResult<MediaReading?>(null);
    public ValueTask DisposeAsync() => ValueTask.CompletedTask;
}
