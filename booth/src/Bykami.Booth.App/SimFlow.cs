using Bykami.Booth.Devices.Windows;
using System.IO;
using System.Threading.Channels;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Core.Protocol;
using Bykami.Booth.Devices.Sim;
using Bykami.Booth.Devices.Fallback;
using Bykami.Booth.Imaging;
using SkiaSharp;

namespace Bykami.Booth.App;

internal sealed class SimFlow : IAsyncDisposable
{
    private readonly Store store;
    private readonly string root;
    private readonly CancellationTokenSource stop = new();
    private readonly Task worker;
    private readonly Task renderer;
    private readonly ClipWorker clips;
    private readonly List<Task> bursts = [];
    private Task pump = Task.CompletedTask;
    private CancellationTokenSource? screen;
    private LiveView? view;
    private bool ClipsEnabled => AppliedConfig?.Features.Clips ?? Dev;
    private readonly Ingest ingest;
    private readonly Package builtin = Catalog.Embedded().Only;
    private static readonly IReadOnlyDictionary<string, string> EmptyTexts = new Dictionary<string, string>();
    private IReadOnlyList<Discovered> discoveredQueues = [];
    private string? session;
    private DateTimeOffset? liveSince;
    private readonly List<IDeviceDriver> cameras;
    private IReadOnlyList<Discovered> discoveredCameras = [];
    public IEnumerable<string> CameraChoices => discoveredCameras.Select(d => d.Descriptor.DriverId).Distinct();
    public ICamera? Camera { get; private set; }
    public Package Offer => Dev || AppliedConfig is null ? builtin : AppliedConfig.ResolveOffer(builtin).Package;
    public BoothConfig? AppliedConfig { get; private set; }
    public bool Configured => Dev || AppliedConfig is not null;
    public int AppliedConfigVersion => Dev ? 0 : AppliedConfig?.Version ?? 0;
    public RolePins? CloudPins { get; private set; }
    public BoothFeatures Features => AppliedConfig?.Features ?? BoothFeatures.Default;
    public IReadOnlyDictionary<string, string> Texts => AppliedConfig?.Texts ?? EmptyTexts;
    public string ConsentVersion => DeliveryConsent.Resolve(AppliedConfig);
    public int RetentionDays => AppliedConfig?.RetentionDays ?? 7;
    public string DataRoot => root;
    public bool Printing { get; private set; }
    public bool IsIdleForConfig => !Printing && Job == null && Db.Live == null && !Recovering;
    public bool IsIdleForExit => IsIdleForConfig;
    public string? InventoryJson { get; private set; }
    public event Action? Changed;

    public Store Db => store;
    public string ConfigRoot { get; }
    public DeviceSettings Settings { get; }
    private readonly TemplateSet templates = new([]);
    public TemplateSet Templates => templates;
    public event Action? TemplatesChanged;
    public SimPayment? Provider { get; }
    public Payment? Charge { get; private set; }
    public bool Dev { get; }
    public IPrinter? Printer { get; private set; }
    public string? CurrentSession => session;
    public bool DigitalDeliveryEnabled => !Dev && AppliedConfig?.Features.DigitalDelivery == true;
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

    private SimFlow(string config, bool dev, DeviceSettings settings, Func<Uri, CancellationToken, Task<bool>>? probe)
    {
        ConfigRoot = config;
        Settings = settings;
        Dev = dev;
        root = Path.GetFullPath(settings.DataRoot, config);
        Directory.CreateDirectory(root);
        ReloadTemplates();
        var hot = Path.GetFullPath(settings.HotFolder, root);
        cameras = [new HotFolderDriver(hot), new DigiCamControlDriver(probe, url: settings.DigiCamControlUrl),
            new WebcamDriver(hot)];
        if (dev) cameras.Insert(0, new CameraDriver(hot));
        if (dev) Provider = new(TimeProvider.System);
        string file = Path.Combine(root, "booth.db");
        bool fresh = !File.Exists(file);
        store = Store.Open(file);
        store.EventsEnabled = !dev;
        if (dev && fresh) store.LoadRoll();
        ingest = new Ingest(store, root, hot);
        clips = new(store, root, message => AppLog.Write(ConfigRoot, message));
        renderer = Task.Run(() => RenderClipsAsync(stop.Token));
        worker = Task.Run(() => ProcessAsync(stop.Token));
    }

    public static async Task<SimFlow> OpenAsync(string root, bool dev,
        Func<Uri, CancellationToken, Task<bool>>? probe = null)
    {
        var settings = DeviceSettings.Load(root);
        var flow = new SimFlow(root, dev, settings, probe);
        await flow.DiscoverCamerasAsync(flow.stop.Token, startup: true);
        if (dev && settings.Printer == "sim-printer") await flow.BindPrinter();
        if (!dev && settings.Printer == "spooler")
        {
            await flow.DiscoverQueuesAsync(default);
            flow.Printer = await flow.OpenSpoolerAsync(default);
            flow.recovery = flow.Reattach();
        }
        flow.RefreshInventory();
        return flow;
    }

    private async Task DiscoverCamerasAsync(CancellationToken ct, bool startup = false)
    {
        var found = new List<Discovered>();
        foreach (var driver in cameras)
        {
            // Keep simulator startup and --self-test offline. Doctor can scan all devices in dev.
            if (startup && Dev && driver.Id is "digicamcontrol" or "webcam-mf" && Settings.Camera != driver.Id) continue;
            try { found.AddRange(await driver.DiscoverAsync(ct).ToArrayAsync(ct)); }
            catch (ArgumentException) { /* Invalid local shutter URL. Explicit binding stays unavailable. */ }
        }
        discoveredCameras = found;
        await BindCameraAsync(ct);
    }

    private async Task BindCameraAsync(CancellationToken ct)
    {
        string? selected = SelectedDriver(DeviceRole.Camera);
        if (Camera?.Descriptor.DriverId == selected || session != null)
        {
            if (Camera != null) await Camera.ProbeAsync(ct);
            return;
        }
        LeaveCapture();
        await pump;
        if (Camera != null) await Camera.DisposeAsync();
        Camera = null;
        var driver = cameras.SingleOrDefault(d => d.Id == selected);
        if (driver == null) return;
        // A discovered first serial would override a technician's webcam name hint.
        var match = selected == "webcam-mf" ? new DeviceMatch(null, Settings.WebcamDevice, null, null)
            : discoveredCameras.FirstOrDefault(d => d.Descriptor.DriverId == selected)?.Match
                ?? new DeviceMatch(null, null, null, null);
        try
        {
            Camera = (ICamera)await driver.OpenAsync(new(driver.Role, driver.Id, match,
                selected == "webcam-mf"
                    ? new() { ["device_id"] = Settings.WebcamDevice, ["name_hint"] = Settings.WebcamNameHint }
                    : new() { ["url"] = Settings.DigiCamControlUrl, ["model"] = Settings.DigiCamControlModel }), ct);
            if (Camera.Health.State != HealthState.Ok) await Camera.ProbeAsync(ct);
        }
        catch (ArgumentException) { Camera = null; }
    }

    public async Task Discover(CancellationToken ct = default)
    {
        using var linked = CancellationTokenSource.CreateLinkedTokenSource(ct, stop.Token);
        await DiscoverCamerasAsync(linked.Token);
        RefreshInventory();
        if (!Dev) await DiscoverQueuesAsync(linked.Token);
    }

    private async Task DiscoverQueuesAsync(CancellationToken token)
    {
        try
        {
            var queues = await new SpoolerDriver().DiscoverAsync(token).ToArrayAsync(token);
            discoveredQueues = queues;
            Inventory = string.Join("\n", queues.Select(q => $"{q.Match.Queue} · {q.Match.Model} · {q.Match.Port}"));
            RefreshInventory();
        }
        catch (System.ComponentModel.Win32Exception e) { Inventory = e.Message; }
    }

    private async Task<IPrinter> OpenSpoolerAsync(CancellationToken ct)
    {
        var driver = new SpoolerDriver();
        return (IPrinter)await driver.OpenAsync(new(driver.Role, driver.Id,
            new(null, null, null, Settings.Queue), new()
            {
                ["queue"] = Settings.Queue,
                ["cut_queue"] = Settings.CutQueue,
                ["strip_mode"] = Settings.StripMode
            }), ct);
    }

    private string? LocalOverride(DeviceRole role) => role switch
    {
        DeviceRole.Camera => Dev
            ? (string.IsNullOrWhiteSpace(Settings.Camera) ? null : Settings.Camera)
            : Settings.Camera switch { null or "" or "sim-camera" => null, _ => Settings.Camera },
        DeviceRole.Printer => Dev
            ? (string.IsNullOrWhiteSpace(Settings.Printer) ? null : Settings.Printer)
            : Settings.Printer switch { null or "" or "sim-printer" => null, _ => Settings.Printer },
        _ => null
    };

    private string? SelectedDriver(DeviceRole role)
    {
        if (Dev)
        {
            string? local = LocalOverride(role);
            if (role == DeviceRole.Camera) return local is "hotfolder" or "digicamcontrol" or "webcam-mf" ? local : "sim-camera";
            if (role == DeviceRole.Printer) return local == "sim-printer" ? "sim-printer" : null;
            return null;
        }
        string? selected = DriverPrecedence.Select(role, AppliedConfig, LocalOverride(role),
            role == DeviceRole.Camera && discoveredCameras.Count == 1 ? CameraChoices : null);
        return string.IsNullOrWhiteSpace(selected) || selected == "off" ? null : selected;
    }

    private void RefreshInventory()
    {
        var items = new List<InventoryItem>();
        foreach (var candidate in discoveredCameras.Select(d => d.Descriptor))
            if (candidate.DriverId != Camera?.Descriptor.DriverId || candidate.Serial != Camera?.Descriptor.Serial)
                items.Add(new InventoryItem(DeviceRole.Camera, candidate.DriverId, candidate.Model, null, candidate.Port));
        if (Camera is not null)
            items.Add(new InventoryItem(DeviceRole.Camera, Camera.Descriptor.DriverId, Camera.Descriptor.Model, null, Camera.Descriptor.Port));
        if (Dev)
        {
            if (Printer is not null)
                items.Add(new InventoryItem(DeviceRole.Printer, Printer.Descriptor.DriverId, Printer.Descriptor.Model,
                    Printer.Descriptor.Facts.TryGetValue("queue", out var queue) ? queue : null, Printer.Descriptor.Port));
        }
        else
        {
            foreach (var discovered in discoveredQueues)
                items.Add(new InventoryItem(DeviceRole.Printer, "spooler", discovered.Descriptor.Model,
                    discovered.Match.Queue, discovered.Match.Port));
            if (items.All(item => item.Role != DeviceRole.Printer) && Printer is not null)
                items.Add(new InventoryItem(DeviceRole.Printer, Printer.Descriptor.DriverId, Printer.Descriptor.Model,
                    Printer.Descriptor.Facts.TryGetValue("queue", out var queue) ? queue : null, Printer.Descriptor.Port));
        }
        InventoryJson = items.Count == 0 ? null : BoothInventory.Serialize(items);
        Changed?.Invoke();
    }

    public bool IsClosedNow(DateTimeOffset now)
    {
        if (Settings.Closed) return true;
        if (Dev || AppliedConfig is null) return false;
        string? timezone = AppliedConfig.Outlet?.Timezone;
        if (string.IsNullOrWhiteSpace(timezone)) return false;
        try
        {
            return BoothSchedule.IsClosed(now, timezone, AppliedConfig);
        }
        catch (Exception error) when (error is TimeZoneNotFoundException or InvalidTimeZoneException or ArgumentException)
        {
            return false;
        }
    }

    public async Task ApplyConfigAsync(BoothConfig config, CancellationToken ct = default)
    {
        ArgumentNullException.ThrowIfNull(config);
        if (Dev) return;
        AppliedConfig = config;
        CloudPins = CloudRolePins(config);
        await ReconcileDriversAsync(ct);
        Changed?.Invoke();
    }

    /// <summary>
    /// Enqueues the chosen photos' derivatives (and any rendered clip GIFs
    /// when the applied config enables clips) for the current session. Local
    /// SQLite only; uploads leave later through the outbox worker. Dev uploads stay local.
    /// </summary>
    public int EnqueueDeliveryUploads(IReadOnlyCollection<string> chosenPaths)
    {
        if ((!Dev && !DigitalDeliveryEnabled) || session is not { } id)
            return 0;
        try
        {
            return store.EnqueueDeliveryUploads(id, root, chosenPaths, ClipsEnabled, localOnly: Dev);
        }
        catch (Exception error)
        {
            AppLog.Write(ConfigRoot, "delivery enqueue gagal: " + error.GetType().Name);
            return 0;
        }
    }

    public static RolePins? CloudRolePins(BoothConfig? config)
        => BoothPins.FromConfig(config);

    private async Task ReconcileDriversAsync(CancellationToken ct)
    {
        if (Dev || Printing || Job is not null) return;
        await BindCameraAsync(ct);
        RefreshInventory();
        string? selected = SelectedDriver(DeviceRole.Printer);
        bool wantSpooler = selected == "spooler";
        bool hasSpooler = Printer?.Descriptor.DriverId == "spooler";
        if (!wantSpooler && hasSpooler)
        {
            var old = Printer!;
            Printer = null;
            await old.DisposeAsync();
            RefreshInventory();
            return;
        }
        if (wantSpooler && !hasSpooler)
        {
            if (Printer is not null)
            {
                var old = Printer;
                Printer = null;
                await old.DisposeAsync();
            }
            await DiscoverQueuesAsync(ct);
            try
            {
                Printer = await OpenSpoolerAsync(ct);
                recovery = Reattach();
            }
            catch (Exception error) when (error is IOException or System.ComponentModel.Win32Exception
                or InvalidOperationException or UnauthorizedAccessException)
            {
                Attention = error.Message;
                Printer = null;
            }
            RefreshInventory();
        }
    }

    public StatusSnapshot CreateStatusSnapshot(DateTimeOffset now)
    {
        string? live = Db.Live;
        long remaining = Db.Remaining;
        int sheets = (int)Math.Clamp(remaining, 0, int.MaxValue);
        bool maintenance = Settings.Maintenance || Recovering || !Configured ||
            Camera?.Health.State != HealthState.Ok || Printer?.Health.State != HealthState.Ok || Dev && !Available;
        var devices = new List<StatusDeviceInfo>
        {
            CameraStatus(),
            PrinterStatus()
        };
        return new StatusSnapshot(
            Printing,
            live is not null,
            IsClosedNow(now),
            maintenance,
            live,
            live is null ? null : liveSince,
            devices,
            sheets,
            Db.PendingOutbox,
            Db.PendingUploads,
            Db.PendingPrintJobs,
            AppliedConfigVersion,
            InventoryJson);
    }

    private StatusDeviceInfo CameraStatus()
    {
        var health = Camera?.Health;
        string driver = Camera?.Descriptor.DriverId ?? SelectedDriver(DeviceRole.Camera) ?? "none";
        return new StatusDeviceInfo(DeviceRole.Camera, driver, Camera?.Descriptor.Model,
            health?.State ?? HealthState.Missing, health?.Code, LocalOverride(DeviceRole.Camera) is not null);
    }

    private StatusDeviceInfo PrinterStatus()
    {
        var health = Printer?.Health;
        string driver = Printer?.Descriptor.DriverId ?? SelectedDriver(DeviceRole.Printer) ?? "none";
        return new StatusDeviceInfo(DeviceRole.Printer, driver, Printer?.Descriptor.Model,
            health?.State ?? HealthState.Missing, health?.Code, LocalOverride(DeviceRole.Printer) is not null);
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

    public void ReloadTemplates()
    {
        var entries = TemplateCatalog.Load(
            Template.BuiltinEntries(),
            Path.Combine(root, SyncedFramesCache.DirectoryName),
            Path.Combine(ConfigRoot, "templates"),
            message => AppLog.Write(ConfigRoot, "template: " + message));
        templates.Store(entries.Select(Template.FromEntry));
        TemplatesChanged?.Invoke();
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
        liveSince = DateTimeOffset.UtcNow;
        if (store.CameraState(id) is not { } state) return Step.Session;
        frame = Templates.ById(state.Frame) ?? Templates.ById(Offer.TemplateId) ?? Templates.All[0];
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
        RefreshInventory();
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
        if (Camera != null) await Camera.ProbeAsync(stop.Token);
        if (Printer != null && !Recovering) await Printer.ProbeAsync(stop.Token);
        if (!Available || !extra && (!Configured || Settings.Maintenance || IsClosedNow(DateTimeOffset.UtcNow)))
            throw new InvalidOperationException();
        if (!extra)
        {
            session = store.Start(AppliedConfig?.Outlet?.Id ?? "sim", Offer, Provider);
            Printed = 0;
            liveSince = DateTimeOffset.UtcNow;
            Changed?.Invoke();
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
        Printing = true;
        Changed?.Invoke();
        try
        {
            await PrintCore(template, paths, filter, cut, test, layout);
        }
        finally
        {
            Printing = false;
            Changed?.Invoke();
        }
    }

    private async Task PrintCore(Template template, string[] paths, string filter, bool cut, bool test, Layout layout)
    {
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
        Printing = true;
        Changed?.Invoke();
        try
        {
            await Printer!.CancelAsync(ticket!, default);
            store.Fail(Job!, "cancelled");
            Job = null;
            Audit(retry ? "retry" : "cancel");
            Settings.Stall = false;
            Settings.Save(ConfigRoot);
            if (Dev) await BindPrinter();
            else
            {
                if (Printer is not null)
                {
                    var old = Printer;
                    Printer = null;
                    await old.DisposeAsync();
                }
                if (SelectedDriver(DeviceRole.Printer) == "spooler")
                {
                    await DiscoverQueuesAsync(default);
                    Printer = await OpenSpoolerAsync(default);
                    RefreshInventory();
                }
            }
            if (retry) await Send(false);
        }
        finally
        {
            Printing = false;
            Changed?.Invoke();
        }
    }

    public LiveView StartPreview()
    {
        if (view != null) return view;
        var camera = Camera ?? throw new InvalidOperationException();
        screen = CancellationTokenSource.CreateLinkedTokenSource(stop.Token);
        var token = screen.Token;
        var previous = pump;
        var current = new LiveView();
        pump = Task.Run(async () =>
        {
            await previous;
            try { await current.PumpAsync(camera.LiveViewAsync(token), token); }
            catch (OperationCanceledException) when (token.IsCancellationRequested) { }
            catch (Exception e) { AppLog.Write(ConfigRoot, "Live view failed " + e.GetType().Name); }
        });
        return view = current;
    }

    public void LeaveCapture()
    {
        screen?.Cancel();
        screen?.Dispose();
        screen = null;
        view = null;
    }

    private async Task RenderClipsAsync(CancellationToken ct)
    {
        using var timer = new PeriodicTimer(TimeSpan.FromSeconds(1));
        while (await timer.WaitForNextTickAsync(ct))
        {
            try { clips.RenderOne(); }
            catch (Exception e) { AppLog.Write(ConfigRoot, "Clip sweep failed " + e.GetType().Name); }
        }
    }

    private async Task SaveBurstAsync(Photo photo, Task<List<LiveFrame>> recording)
    {
        try { clips.FileBurst(photo, await recording); }
        catch (Exception e) { AppLog.Write(ConfigRoot, "Clip filing failed " + e.GetType().Name); }
    }

    public async Task<string> CaptureAsync(CancellationToken ct)
    {
        var id = session ?? throw new InvalidOperationException();
        var camera = Camera ?? throw new InvalidOperationException();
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
            var recording = ClipsEnabled && camera.Capabilities is { Motion: true, LiveView: true }
                ? StartPreview().RecordAsync(DateTimeOffset.UtcNow, screen!.Token) : null;
            var outcome = await Task.Run(() => camera.CaptureAsync(new(id), token), token);
            if (outcome is CaptureOutcome.Waiting) timeout.CancelAfter(TimeSpan.FromSeconds(60));
            var photo = await CaptureWait.NextAsync(arrivals.Reader, id, outcome, token);
            hash = photo.Hash;
            if (recording != null)
            {
                bursts.RemoveAll(task => task.IsCompleted);
                bursts.Add(Task.Run(() => SaveBurstAsync(photo, recording)));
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
        liveSince = null;
        Changed?.Invoke();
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
        if (Camera?.Capabilities.Motion == true && ClipsEnabled)
            await VerifyClipAsync(path, photo);
        Finish();
    }

    private async Task VerifyClipAsync(string path, Photo photo)
    {
        EnqueueDeliveryUploads([path]);
        var photoId = store.PhotoId(photo.Hash)!;
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(20));
        while (store.ByPhoto(photoId)?.GifPath == null)
            await Task.Delay(100, deadline.Token);
        LeaveCapture();
        var clip = store.ByPhoto(photoId)!;
        string gif = Path.Combine(root, clip.GifPath!);
        using var codec = SKCodec.Create(gif);
        using var first = SKBitmap.Decode(codec);
        var uploads = store.DueOutbox("upload", long.MaxValue)
            .Select(row => System.Text.Json.JsonSerializer.Deserialize<OutboxUploadPayload>(row.Payload)!);
        if (clip.Frames is < 2 or > 100 || codec.FrameCount != clip.Frames ||
            Math.Max(codec.Info.Width, codec.Info.Height) != 720 || codec.FrameInfo.Any(f => f.Duration != 50) ||
            first.Pixels.Distinct().Take(257).Count() > 256 ||
            uploads.Count(u => u.LocalOnly && u.PhotoId == photoId && u.Kind == "clip" && u.Path == clip.GifPath) != 1)
            throw new InvalidDataException("Clip verification failed");
    }

    public async ValueTask DisposeAsync()
    {
        LeaveCapture();
        stop.Cancel();
        try { await Task.WhenAll([worker, recovery, pump, renderer, .. bursts]); }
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
