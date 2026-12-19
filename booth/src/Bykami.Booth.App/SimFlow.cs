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
    public ICamera Camera { get; }
    public Package Offer { get; } = Catalog.Embedded().Only;

    private SimFlow(string root, ICamera camera)
    {
        this.root = root;
        Camera = camera;
        store = Store.Open(Path.Combine(root, "booth.db"));
        ingest = new Ingest(store, root);
        worker = Task.Run(() => ProcessAsync(stop.Token));
    }

    public static async Task<SimFlow> OpenAsync(string root)
    {
        var driver = new CameraDriver(Path.Combine(root, "hot"));
        var found = await driver.DiscoverAsync(default).SingleAsync();
        var camera = (ICamera)await driver.OpenAsync(new(driver.Role, driver.Id, found.Match, new()), default);
        try { return new(root, camera); }
        catch { await camera.DisposeAsync(); throw; }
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

    public void Start()
    {
        // The frozen sessions schema requires paid_at for every open session.
        session = store.Start("sim", Offer, new SimPayment(TimeProvider.System));
        store.MarkPaid(session);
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
            var outcome = await Task.Run(() => Camera.CaptureAsync(new(id), token), token);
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
        if (session != null) store.Close(session);
        session = null;
    }

    public async Task SelfTestAsync()
    {
        Start();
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
        try { await worker; }
        catch (OperationCanceledException) when (stop.IsCancellationRequested) { }
        finally
        {
            Finish();
            await Camera.DisposeAsync();
            store.Dispose();
            stop.Dispose();
        }
    }
}
