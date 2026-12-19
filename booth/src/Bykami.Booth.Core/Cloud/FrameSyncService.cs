using System.Security.Cryptography;

namespace Bykami.Booth.Core.Cloud;

/// <summary>Result of one sync/report attempt, for operator status and diagnostics.</summary>
public sealed record FrameSyncResult(
    DateTimeOffset At,
    bool Skipped,
    bool Ok,
    bool Changed,
    bool ReportOk,
    int Uploaded,
    string? Error,
    string? ReportError);

/// <summary>
/// Polls the cloud frame catalogue into <c>&lt;dataRoot&gt;/frames</c> and
/// reports the booth's live template set (built-in + synced + local) plus any
/// artwork the server has not seen yet. Frames are a cache: every failure is
/// logged and the installed frames stay in place.
/// </summary>
public sealed class FrameSyncService
{
    public static readonly TimeSpan DefaultInterval = TimeSpan.FromMinutes(5);

    private readonly BoothApiClient api;
    private readonly string dataRoot;
    private readonly string configRoot;
    private readonly Func<BoothCredential?> credential;
    private readonly Func<IReadOnlyList<TemplateEntry>>? builtinTemplates;
    private readonly Action<string>? log;
    private readonly TimeProvider clock;
    private readonly SemaphoreSlim gate = new(1, 1);
    private readonly HashSet<string> uploadedHashes = new(StringComparer.Ordinal);
    private FrameSyncResult? lastResult;

    public FrameSyncService(
        BoothApiClient api,
        string dataRoot,
        string configRoot,
        Func<BoothCredential?> credential,
        Func<IReadOnlyList<TemplateEntry>>? builtinTemplates = null,
        Action<string>? log = null,
        TimeProvider? clock = null,
        TimeSpan? pollInterval = null)
    {
        this.api = api ?? throw new ArgumentNullException(nameof(api));
        ArgumentException.ThrowIfNullOrWhiteSpace(dataRoot);
        ArgumentException.ThrowIfNullOrWhiteSpace(configRoot);
        this.dataRoot = Path.GetFullPath(dataRoot);
        this.configRoot = Path.GetFullPath(configRoot);
        this.credential = credential ?? throw new ArgumentNullException(nameof(credential));
        this.builtinTemplates = builtinTemplates;
        this.log = log;
        this.clock = clock ?? TimeProvider.System;
        PollInterval = pollInterval is { } interval && interval > TimeSpan.Zero ? interval : DefaultInterval;
    }

    public TimeSpan PollInterval { get; }
    public string SyncedDirectory => Path.Combine(dataRoot, SyncedFramesCache.DirectoryName);
    public string LocalTemplatesDirectory => Path.Combine(configRoot, "templates");

    public FrameSyncResult? LastResult => Volatile.Read(ref lastResult);
    public DateTimeOffset? LastSyncAt => LastResult?.At;

    /// <summary>Raised by <see cref="RunAsync"/> after each poll cycle.</summary>
    public event Action<FrameSyncResult>? SyncCompleted;

    /// <summary>
    /// Polls immediately and every <see cref="PollInterval"/> until cancelled.
    /// Individual failures are reported through <see cref="LastResult"/> and
    /// the log; they never stop the loop.
    /// </summary>
    public async Task RunAsync(CancellationToken ct = default)
    {
        while (!ct.IsCancellationRequested)
        {
            FrameSyncResult result;
            try
            {
                result = await SyncAsync(ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                break;
            }
            catch (Exception error)
            {
                string detail = Describe(error);
                log?.Invoke($"worker sinkronisasi frame: {error.GetType().Name}: {detail}");
                result = new FrameSyncResult(clock.GetUtcNow(), false, false, false, false, 0, detail, null);
            }
            SyncCompleted?.Invoke(result);
            try
            {
                await Task.Delay(PollInterval, clock, ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException)
            {
                break;
            }
        }
    }

    /// <summary>
    /// Fetches the manifest, installs changed frames atomically into
    /// <c>&lt;dataRoot&gt;/frames</c>, then reports the merged template set and
    /// uploads wanted artwork. Serialized so concurrent callers never overlap.
    /// </summary>
    public async Task<FrameSyncResult> SyncAsync(CancellationToken ct = default)
    {
        await gate.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            DateTimeOffset now = clock.GetUtcNow();
            var current = credential();
            if (current is null)
            {
                var skipped = new FrameSyncResult(now, true, false, false, false, 0, null, null);
                Volatile.Write(ref lastResult, skipped);
                return skipped;
            }

            bool ok = true;
            bool changed = false;
            string? error = null;
            try
            {
                string manifest = await api.GetFramesAsync(ct).ConfigureAwait(false);
                changed = await Task.Run(() => Frames.Sync(
                    SyncedDirectory,
                    manifest,
                    id => api.DownloadFrameAsync(id, ct).GetAwaiter().GetResult(),
                    clock.GetUtcNow(),
                    () => log?.Invoke("jam booth berselisih dengan server lebih dari satu jam")), ct)
                    .ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception exception)
            {
                ok = false;
                error = Describe(exception);
                log?.Invoke(
                    $"sinkronisasi frame gagal; frame yang sudah terpasang dipertahankan: {exception.GetType().Name}: {error}");
            }

            bool reportOk = false;
            int uploaded = 0;
            string? reportError = null;
            try
            {
                (reportOk, uploaded, reportError) = await ReportCoreAsync(current, ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception exception)
            {
                reportError = Describe(exception);
                reportOk = false;
                log?.Invoke($"laporan template gagal: {exception.GetType().Name}: {reportError}");
            }

            var result = new FrameSyncResult(clock.GetUtcNow(), false, ok, changed, reportOk, uploaded, error, reportError);
            Volatile.Write(ref lastResult, result);
            return result;
        }
        finally
        {
            gate.Release();
        }
    }

    private async Task<(bool Ok, int Uploaded, string? Error)> ReportCoreAsync(
        BoothCredential current, CancellationToken ct)
    {
        var designs = BuildDesigns(ActiveTemplates());
        IReadOnlyList<string> want;
        try
        {
            want = await api.ReportTemplatesAsync(current.Outlet.Code, designs, ct).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception exception)
        {
            string detail = Describe(exception);
            log?.Invoke($"tidak bisa melaporkan template ke server: {exception.GetType().Name}: {detail}");
            return (false, 0, detail);
        }
        if (want.Count == 0) return (true, 0, null);

        var byHash = new Dictionary<string, byte[]>(StringComparer.Ordinal);
        foreach (var design in designs)
        {
            if (!string.IsNullOrEmpty(design.Sha256) && design.Png is not null)
                byHash[design.Sha256] = design.Png;
        }
        int uploaded = 0;
        var attempted = new HashSet<string>(StringComparer.Ordinal);
        foreach (string sum in want)
        {
            if (string.IsNullOrEmpty(sum) || !attempted.Add(sum)) continue;
            if (uploadedHashes.Contains(sum)) continue;
            if (!byHash.TryGetValue(sum, out byte[]? png))
            {
                log?.Invoke($"server meminta artwork yang tidak dilaporkan booth: {sum}");
                continue;
            }
            try
            {
                await api.PutTemplateArtAsync(sum, png, ct).ConfigureAwait(false);
                uploadedHashes.Add(sum);
                uploaded++;
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception exception)
            {
                log?.Invoke($"gagal mengunggah artwork {sum}: {exception.GetType().Name}: {Describe(exception)}");
            }
        }
        return (true, uploaded, null);
    }

    private IReadOnlyList<TemplateDesign> BuildDesigns(IReadOnlyList<TemplateEntry> entries)
    {
        var designs = new List<TemplateDesign>(entries.Count);
        foreach (var entry in entries)
        {
            string sha256 = "";
            byte[]? png = null;
            if (!string.IsNullOrEmpty(entry.Overlay))
            {
                try
                {
                    using var stream = entry.OpenAsset("overlay");
                    using var memory = new MemoryStream();
                    stream.CopyTo(memory);
                    png = memory.ToArray();
                    sha256 = Convert.ToHexStringLower(SHA256.HashData(png));
                }
                catch (Exception exception) when (exception is IOException or UnauthorizedAccessException or
                    InvalidDataException or NotSupportedException)
                {
                    log?.Invoke(
                        $"artwork template {entry.Id} tidak bisa dibaca untuk laporan; dilaporkan tanpa preview: {exception.Message}");
                    png = null;
                    sha256 = "";
                }
            }
            designs.Add(new TemplateDesign(entry.Id, entry.Name, entry.Layout, entry.Cells, sha256, png));
        }
        return designs;
    }

    private IReadOnlyList<TemplateEntry> ActiveTemplates()
    {
        var builtin = builtinTemplates?.Invoke() ?? Array.Empty<TemplateEntry>();
        return TemplateCatalog.Load(builtin, SyncedDirectory, LocalTemplatesDirectory, log);
    }

    private static string Describe(Exception error) => error switch
    {
        BoothApiException api => api.Error,
        BoothApiTransportException transport => transport.TimedOut ? "timeout" : "jaringan tidak tersedia",
        BoothApiProtocolException protocol => protocol.Message,
        InvalidDataException invalid => invalid.Message,
        _ => error.Message
    };
}
