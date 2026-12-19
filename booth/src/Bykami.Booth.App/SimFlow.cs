using Bykami.Booth.Devices.Windows;
using System.IO;
using System.Threading.Channels;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Devices.Sim;
using Bykami.Booth.Imaging;
using SkiaSharp;

namespace Bykami.Booth.App;

internal sealed class SimFlow : IAsyncDisposable
{
    private readonly Store store;
    private readonly string root;
    private readonly CancellationTokenSource stop = new();
    private readonly Task worker;
    private readonly Ingest ingest;
    private string? session;
    public ICamera? Camera { get; }
    public Package Offer { get; } = Catalog.Embedded().Only;

    public Store Db => store;
    public string ConfigRoot { get; }
    public DeviceSettings Settings { get; }
    public SimPayment? Provider { get; }
    public Payment? Charge { get; private set; }
    public bool Dev { get; }
    public IPrinter? Printer { get; private set; }
    private Task recovery = Task.CompletedTask;
    public string? Attention { get; private set; }
    public string Inventory { get; private set; } = "";
    public bool Recovering => !recovery.IsCompleted;
    public string? Job { get; private set; }
    private PrintRequest? request;
    private SpoolTicket? ticket;
    public int Printed { get; private set; }
    public bool CanPrint => session != null && store.Allowance(session) > Printed;
    public bool Ready => Provider != null && Camera != null && Printer != null;

    public bool Available => !Recovering && Ready && Camera!.Health.State == HealthState.Ok &&
        Printer!.Health.State == HealthState.Ok && store.Remaining >= Offer.PrintCopies;

    private SimFlow(string config, bool dev, DeviceSettings settings, ICamera? camera)
    {
        ConfigRoot = config;
        Settings = settings;
        Dev = dev;
        root = Path.GetFullPath(settings.DataRoot, config);
        Directory.CreateDirectory(root);
        Camera = camera;
        if (dev) Provider = new(TimeProvider.System);
        string file = Path.Combine(root, "booth.db");
        bool fresh = !File.Exists(file);
        store = Store.Open(file);
        if (dev && fresh) store.LoadRoll();
        ingest = new Ingest(store, root, Path.GetFullPath(settings.HotFolder, root));
        worker = camera == null ? Task.CompletedTask : Task.Run(() => ProcessAsync(stop.Token));
    }

    public static async Task<SimFlow> OpenAsync(string root, bool dev)
    {
        var settings = DeviceSettings.Load(root);
        ICamera? camera = null;
        if (dev && settings.Camera == "sim-camera")
        {
            var driver = new CameraDriver(Path.GetFullPath(settings.HotFolder, Path.GetFullPath(settings.DataRoot, root)));
            var found = await driver.DiscoverAsync(default).SingleAsync();
            camera = (ICamera)await driver.OpenAsync(new(driver.Role, driver.Id, found.Match, new()), default);
        }
        var flow = new SimFlow(root, dev, settings, camera);
        if (dev && settings.Printer == "sim-printer") await flow.BindPrinter();
        if (!dev && settings.Printer == "spooler")
        {
            var driver = new SpoolerDriver();
            await flow.Discover();
            flow.Printer = (IPrinter)await driver.OpenAsync(new(driver.Role, driver.Id,
                new(null,null,null,settings.Queue), new()
                {
                    ["queue"] = settings.Queue, ["cut_queue"] = settings.CutQueue, ["strip_mode"] = settings.StripMode
                }), default);
            flow.recovery = flow.Reattach();
        }
        return flow;
    }

    public async Task Discover()
    {
        if (Dev) return;
        try
        {
            var queues = await new SpoolerDriver().DiscoverAsync(stop.Token).ToArrayAsync(stop.Token);
            Inventory = string.Join("\n", queues.Select(q => $"{q.Match.Queue} · {q.Match.Model} · {q.Match.Port}"));
        }
        catch (System.ComponentModel.Win32Exception e) { Inventory = e.Message; }
    }

    private async Task Reattach()
    {
        foreach (var (id, handle) in store.RecoverPrints())
        {
            if (handle.Queue == "sim-printer") { store.Fail(id, "sim restarted"); continue; }
            try
            {
                var result = await MonitorAsync(Printer!, handle, store.RemainingBudget(id), true,
                    reason => Attention = reason, stop.Token);
                if (result.State == PrintState.Done) store.Complete(id);
                else store.Fail(id, result.Reason!);
            }
            catch (OperationCanceledException) when (stop.IsCancellationRequested) { return; }
            catch (Exception e) { Attention = $"Periksa antrean {handle.Queue} · {e.Message}"; return; }
        }
        await Printer!.ProbeAsync(stop.Token);
    }

    internal static async Task<PrintProgress> MonitorAsync(IPrinter printer, SpoolTicket handle,
        TimeSpan budget, bool restarted, Action<string?> attention, CancellationToken ct)
    {
        var clock = System.Diagnostics.Stopwatch.StartNew();
        while (true)
        {
            var status = await printer.PollAsync(handle, ct);
            attention(status.State == PrintState.Stalled ? status.Reason : null);
            if (status.State == PrintState.Done) return status;
            if (status.State == PrintState.Gone)
                return restarted || status.Reason != null ? new(PrintState.Failed, "interrupted") : new(PrintState.Done);
            if (status.State == PrintState.Failed || clock.Elapsed >= budget)
            {
                if (status.Reason != "cancelled") await printer.CancelAsync(handle, ct);
                return new(PrintState.Failed, status.Reason ?? "timeout");
            }
            await Task.Delay(500, ct);
        }
    }

    public Step Resume(List<string> paths, Kiosk ui, ref Template frame, ref bool cut)
    {
        if (!Ready || store.LiveSimulation is not string id) return Step.Attract;
        // Simulated charges live only in memory. Never restore a pending charge as paid.
        if (store.State(id) == "awaiting_payment")
        {
            store.Abandon(id);
            return Step.Attract;
        }
        session = id;
        if (store.CameraState(id) is not { } state) return Step.Session;
        frame = Template.Builtin().Single(t => t.Id == state.Frame);
        cut = state.Cut;
        ui.Restore(state.Remaining);
        foreach (var photo in store.Photos(id))
            paths.Add(Path.Combine(root, store.DerivedPath(id, photo.Hash) ?? photo.Path));
        foreach (var (job, handle) in store.RecoverPrints())
            if (handle.Queue == "sim-printer") store.Fail(job, "sim restarted");
        Printed = (int)store.CopiesForSession(id);
        return Printed > 0 || paths.Count > 0 && state.Remaining == 0 ? Step.Review : Step.Capture;
    }

    public void Remember(Template template, bool cut, long remaining) =>
        store.SaveCamera(session!, template.Id, cut, remaining);

    private async Task BindPrinter()
    {
        if (Printer != null) await Printer.DisposeAsync();
        var driver = new PrinterDriver(root);
        var found = await driver.DiscoverAsync(default).SingleAsync();
        Printer = (IPrinter)await driver.OpenAsync(new(driver.Role, driver.Id, found.Match,
            new() { ["speedFactor"] = 10d, ["stall"] = Settings.Stall }), default);
    }

    private async Task ProcessAsync(CancellationToken ct)
    {
        ingest.Recover();
        using var timer = new PeriodicTimer(TimeSpan.FromMilliseconds(500));
        do
        {
            ingest.Sweep(DateTimeOffset.UtcNow);
            foreach (var photo in store.PendingDerivatives())
            {
                ct.ThrowIfCancellationRequested();
                string path = $"derived/{photo.Session ?? "unassigned"}/{Path.GetFileName(photo.Path)}";
                try
                {
                    ImagingFiles.Derive(Path.Combine(root, photo.Path), Path.Combine(root, path));
                    store.SetDerived(photo.Hash, path);
                }
                catch (Exception e) when (e is IOException or InvalidDataException or UnauthorizedAccessException)
                {
                    System.Diagnostics.Trace.WriteLine(e.GetType().Name);
                }
            }
        } while (await timer.WaitForNextTickAsync(ct));
    }

    public async Task Buy(bool extra = false)
    {
        if (Printer != null && !Recovering) await Printer.ProbeAsync(stop.Token);
        if (!Available || !extra && (Settings.Closed || Settings.Maintenance)) throw new InvalidOperationException();
        if (!extra)
        {
            session = store.Start("sim", Offer, Provider);
            Printed = 0;
        }
        try { Charge = await store.CreateAsync(session!, extra ? ExtraPrice : Offer.PriceIdr, Provider!, extra); }
        catch
        {
            if (!extra) Finish();
            throw;
        }
    }

    public const int ExtraPrice = 15000;
    public void Settle() => Provider!.Resolve(Charge!.ExternalId, ChargeState.Settled);
    public Task<Payment> Poll() => store.RefreshAsync(Charge!.Id, Provider!);

    public async Task CancelCharge()
    {
        await Provider!.CancelAsync(Charge!.ExternalId, stop.Token);
        await Poll();
        if (!Charge.Reprint) Finish();
    }

    public void Audit(string action) => File.AppendAllText(Path.Combine(ConfigRoot, "operator.log"),
        $"{DateTimeOffset.UtcNow:u} {action}\n");

    public async Task Print(Template template, string[] paths, string filter, bool cut, bool test = false, Layout layout = Layout.FourR)
    {
        Attention = null;
        var path = Path.Combine(root, "sheets", $"{Guid.NewGuid():N}.jpg");
        Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        await Task.Run(() =>
        {
            if (test)
            {
                using var image = template.Preview([], "asli", 1800);
                var spec = PrintSpec.For(layout);
                bool twoUp = layout == Layout.Strip2x6 && Printer!.Capabilities.Strip == StripMode.App4x6TwoUp;
                using var sheet = new SKBitmap(twoUp ? 1200 : spec.Width, spec.Height);
                using var canvas = new SKCanvas(sheet);
                canvas.Clear(SKColors.White);
                for (int x = 0; x < sheet.Width; x += spec.Width)
                {
                    var rect = SKRect.Create(x, 0, spec.Width, spec.Height);
                    if (layout == Layout.Strip2x6)
                        canvas.DrawBitmap(image, SKRect.Create(0,0,600,1800), rect);
                    else canvas.DrawBitmap(image, rect);
                }
                ImagingFiles.Jpeg(sheet, path, 95);
            }
            else
            {
                var originals = store.Photos(session).ToDictionary(
                    p => Path.GetFullPath(store.DerivedPath(session!, p.Hash) ?? p.Path, root),
                    p => Path.Combine(root, p.Path));
                template.Sheet(paths.Select(p => originals.GetValueOrDefault(p, p)).ToArray(), filter, path);
            }
        });
        request = new(path, layout, 1, cut);
        if (test) Audit("test print");
        else if (Settings.LogLevel == "Debug") Audit("print submitted");
        await Send(test);
    }

    private async Task Send(bool test)
    {
        if (!test)
        {
            Job = store.Submit(session!, request! with { SheetPath = Path.GetRelativePath(root, request!.SheetPath) });
            if (store.Claim() != Job) throw new InvalidOperationException();
        }
        try
        {
            ticket = null;
            ticket = await Printer!.SubmitAsync(request!, stop.Token);
            if (!test) store.Attach(Job!, ticket);
            if (!Dev)
            {
                var spec = PrintSpec.For(request!.Layout);
                var result = await MonitorAsync(Printer, ticket, spec.Budget(request.Copies), false,
                    reason => Attention = reason, stop.Token);
                ticket = null;
                if (result.State != PrintState.Done)
                {
                    Attention = result.Reason;
                    throw new IOException(result.Reason);
                }
                if (test) store.Adjust(-spec.Sheets(request.Copies), "test print");
                else { store.Complete(Job!); Printed++; Job = null; }
                await Printer.ProbeAsync(stop.Token);
                return;
            }
            while (true)
            {
                await Task.Delay(200, stop.Token);
                var progress = await Printer.PollAsync(ticket, stop.Token);
                if (progress.State == PrintState.Stalled && !test) return;
                if (progress.State == PrintState.Printing || progress.State == PrintState.Queued) continue;
                if (progress.State != PrintState.Done) throw new IOException();
                if (test) store.Adjust(-1, "test print");
                else
                {
                    store.Complete(Job!);
                    Printed++;
                    Job = null;
                }
                return;
            }
        }
        catch
        {
            if (!Dev && ticket != null && !test)
            {
                // Leave the attached ticket for recovery if cancellation could not be confirmed.
                Job = null;
                throw;
            }
            if (test && ticket != null)
            {
                Attention = $"Periksa antrean {ticket.Queue} · {ticket.JobId}";
                await Printer!.CancelAsync(ticket, default);
            }
            if (Job != null) store.Fail(Job, Dev ? "sim" : "spooler");
            Job = null;
            throw;
        }
    }

    public async Task ResolveJob(bool retry)
    {
        await Printer!.CancelAsync(ticket!, default);
        store.Fail(Job!, "cancelled");
        Job = null;
        Audit(retry ? "retry" : "cancel");
        Settings.Stall = false;
        Settings.Save(ConfigRoot);
        await BindPrinter();
        if (retry) await Send(false);
    }

    public async Task<string> CaptureAsync(CancellationToken ct)
    {
        var id = session ?? throw new InvalidOperationException();
        if (store.MayFire(id) != Shutter.Ready) throw new InvalidOperationException();
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(ct, stop.Token);
        timeout.CancelAfter(TimeSpan.FromSeconds(15));
        var token = timeout.Token;
        var arrivals = Channel.CreateUnbounded<(string Name, Photo Photo)>();
        void OnLanded(string name, Photo photo) => arrivals.Writer.TryWrite((name, photo));
        ingest.Landed += OnLanded;
        string hash;
        try
        {
            var outcome = await Task.Run(() => Camera!.CaptureAsync(new(id), token), token);
            if (outcome is not CaptureOutcome.Accepted ok) throw new IOException("Capture refused");
            while (true)
            {
                var arrival = await arrivals.Reader.ReadAsync(token);
                if (arrival.Name != ok.ExpectedFileName || arrival.Photo.Session != id) continue;
                hash = arrival.Photo.Hash;
                break;
            }
        }
        finally { ingest.Landed -= OnLanded; }
        while (true)
        {
            if (worker.IsCompleted) await worker;
            if (store.DerivedPath(id, hash) is string rel) return Path.GetFullPath(Path.Combine(root, rel));
            await Task.Delay(50, token);
        }
    }

    public void Finish()
    {
        if (Job != null) store.Fail(Job, "closed");
        if (session != null && store.State(session) == "awaiting_payment") store.Abandon(session);
        else if (session != null) store.Close(session);
        session = null;
    }

    public async Task SelfTestAsync()
    {
        await Buy();
        Settle();
        await Poll();
        string path = await CaptureAsync(stop.Token);
        var photo = store.Photos(session).Single();
        using var image = SKBitmap.Decode(path);
        if (photo.Session != session || !File.Exists(Path.Combine(root, photo.Path)) ||
            !path.EndsWith(store.DerivedPath(session!, photo.Hash)!.Replace('/', Path.DirectorySeparatorChar), StringComparison.Ordinal)
            || image == null || image.Width != 2048 || image.Height != 1365)
            throw new InvalidDataException("Capture verification failed");
        Finish();
    }

    public async ValueTask DisposeAsync()
    {
        stop.Cancel();
        try { await Task.WhenAll(worker, recovery); }
        catch (OperationCanceledException) when (stop.IsCancellationRequested) { }
        finally
        {
            Finish();
            if (Camera != null) await Camera.DisposeAsync();
            if (Printer != null) await Printer.DisposeAsync();
            store.Dispose();
            stop.Dispose();
        }
    }
}
