using System.Net;
using System.Security.Cryptography;
using System.Text.Json;

namespace Bykami.Booth.Core.Cloud;

/// <summary>
/// Drains the local SQLite outbox: uploads (gallery, presigned PUT, complete)
/// and telemetry events. Portable and clock-injectable; the App starts it only
/// in production and only flushes when an enrolled credential is available.
/// Logs and last_error never contain tokens, signed URLs, phones or response
/// bodies.
/// </summary>
public sealed class OutboxWorker
{
    public const int MaxEventBatch = 100;
    public const int MaxEventBatchBytes = 256 << 10;
    public const int RetryBaseSeconds = 1;
    public const int RetryCapSeconds = 300;
    public const int DefaultIntervalSeconds = 5;
    public const int MaxUploadBytes = BoothApiClient.MaxUploadBytes;

    private static readonly JsonSerializerOptions EventJson = new()
    {
        Converters = { new Rfc3339DateTimeOffsetConverter() }
    };

    private readonly BoothApiClient api;
    private readonly Store store;
    private readonly string root;
    private readonly Action<string>? log;
    private readonly TimeProvider clock;
    private readonly Random random;
    private readonly Func<bool>? enabled;
    private readonly Dictionary<string, string> galleries = new(StringComparer.Ordinal);
    private readonly SemaphoreSlim signal = new(0, 1);
    private readonly SemaphoreSlim flushGate = new(1, 1);

    public OutboxWorker(BoothApiClient api, Store store, string root, Action<string>? log = null,
        TimeProvider? clock = null, Random? random = null, Func<bool>? enabled = null)
    {
        this.api = api ?? throw new ArgumentNullException(nameof(api));
        this.store = store ?? throw new ArgumentNullException(nameof(store));
        ArgumentException.ThrowIfNullOrWhiteSpace(root);
        this.root = Path.GetFullPath(root);
        this.log = log;
        this.clock = clock ?? TimeProvider.System;
        this.random = random ?? Random.Shared;
        this.enabled = enabled;
    }

    public void Signal()
    {
        try { signal.Release(); }
        catch (SemaphoreFullException) { }
        catch (ObjectDisposedException) { }
    }

    public async Task RunAsync(CancellationToken ct = default)
    {
        while (!ct.IsCancellationRequested)
        {
            try
            {
                if (enabled?.Invoke() != false)
                    await FlushOnceAsync(ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                break;
            }
            catch (Exception error)
            {
                Log("outbox loop error: " + error.GetType().Name);
            }
            try
            {
                await signal.WaitAsync(TimeSpan.FromSeconds(DefaultIntervalSeconds), ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException)
            {
                break;
            }
        }
    }

    public async Task<int> FlushOnceAsync(CancellationToken ct = default)
    {
        if (enabled?.Invoke() == false) return 0;
        await flushGate.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            int processed = 0;
            foreach (var item in store.DueOutbox("upload", Now()))
            {
                ct.ThrowIfCancellationRequested();
                await ProcessUploadAsync(item, ct).ConfigureAwait(false);
                processed++;
            }

            var parsed = new List<ParsedEvent>();
            foreach (var item in store.DueOutbox("event", Now()))
            {
                if (TryParseEvent(item, out var parsedEvent))
                    parsed.Add(parsedEvent);
                else
                {
                    Terminal(item, "invalid payload");
                    Log("outbox event failed permanently error=invalid payload");
                }
            }

            var batch = new List<ParsedEvent>();
            foreach (var row in parsed)
            {
                ct.ThrowIfCancellationRequested();
                if (batch.Count >= MaxEventBatch || batch.Count > 0 && SerializedBatchBytes(With(batch, row)) > MaxEventBatchBytes)
                {
                    await ProcessEventsAsync(batch, ct).ConfigureAwait(false);
                    processed += batch.Count;
                    batch = [];
                }
                if (SerializedBatchBytes([row]) > MaxEventBatchBytes)
                {
                    Terminal(row.Item, "event too large");
                    Log("outbox event failed permanently error=event too large");
                    continue;
                }
                batch.Add(row);
            }
            if (batch.Count > 0)
            {
                await ProcessEventsAsync(batch, ct).ConfigureAwait(false);
                processed += batch.Count;
            }
            return processed;
        }
        finally
        {
            flushGate.Release();
        }
    }

    private async Task ProcessUploadAsync(OutboxItem item, CancellationToken ct)
    {
        OutboxUploadPayload? payload;
        try
        {
            payload = JsonSerializer.Deserialize<OutboxUploadPayload>(item.Payload, EventJson);
        }
        catch (JsonException)
        {
            payload = null;
        }
        if (payload is null || !ValidUploadPayload(payload, out string fullPath))
        {
            Terminal(item, "invalid payload");
            Log("outbox upload failed permanently error=invalid payload");
            return;
        }
        if (payload.LocalOnly)
        {
            store.CompleteOutbox(item.Id, Now(), "local development");
            return;
        }
        if (!File.Exists(fullPath))
        {
            store.CompleteOutbox(item.Id, Now(), "missing file", addAttempt: true);
            Log("outbox upload skipped: missing file");
            return;
        }

        byte[] bytes;
        try
        {
            bytes = await File.ReadAllBytesAsync(fullPath, ct).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception error) when (error is FileNotFoundException or DirectoryNotFoundException)
        {
            store.CompleteOutbox(item.Id, Now(), "missing file", addAttempt: true);
            Log("outbox upload skipped: missing file");
            return;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            Retry(item, "read error");
            Log("outbox upload retry error=read error");
            return;
        }
        if (bytes.Length is < 1 or > MaxUploadBytes)
        {
            Terminal(item, "invalid size");
            Log("outbox upload failed permanently error=invalid size");
            return;
        }

        string digest = Convert.ToHexStringLower(SHA256.HashData(bytes));
        try
        {
            if (!galleries.ContainsKey(payload.SessionId))
            {
                var gallery = await api.CreateGalleryAsync(payload.SessionId, ct).ConfigureAwait(false);
                galleries[payload.SessionId] = gallery.GalleryId;
            }
            var upload = await api.CreateUploadAsync(payload.SessionId, payload.PhotoId, payload.Kind,
                digest, bytes.Length, payload.ContentType, ct).ConfigureAwait(false);
            await api.UploadToSignedUrlAsync(upload.PutUrl, bytes, payload.ContentType, ct).ConfigureAwait(false);
            await api.CompleteUploadAsync(upload.UploadId, ct).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception error) when (IsClassified(error))
        {
            if (error is BoothApiException { StatusCode: HttpStatusCode.NotFound or HttpStatusCode.Gone })
                galleries.Remove(payload.SessionId);
            string reason = Reason(error);
            if (IsPermanent(error))
            {
                Terminal(item, reason);
                Log($"outbox upload failed permanently kind={payload.Kind} error={reason}");
            }
            else
            {
                Retry(item, reason);
                Log($"outbox upload retry kind={payload.Kind} error={reason}");
            }
            return;
        }

        // Mark the photo acknowledged before the outbox row so a crash between
        // the two can only cause an idempotent retry, never an unprotected
        // derivative that was never uploaded.
        if (payload.Kind == "photo" && !string.IsNullOrWhiteSpace(payload.ContentHash))
            store.AcknowledgeUpload(payload.ContentHash);
        store.CompleteOutbox(item.Id, Now());
        Log($"outbox upload sent kind={payload.Kind}");
    }

    private async Task ProcessEventsAsync(List<ParsedEvent> batch, CancellationToken ct)
    {
        var events = batch.Select(row => row.Event).ToArray();
        try
        {
            var response = await api.PostEventsAsync(events, ct).ConfigureAwait(false);
            var acknowledged = new HashSet<string>(response.Accepted ?? [], StringComparer.Ordinal);
            acknowledged.UnionWith(response.Duplicates ?? []);
            int missing = 0;
            foreach (var row in batch)
            {
                if (acknowledged.Contains(row.Event.Id))
                    store.CompleteOutbox(row.Item.Id, Now());
                else
                {
                    Retry(row.Item, "unacknowledged");
                    missing++;
                }
            }
            if (missing == 0)
                Log($"outbox events sent count={batch.Count}");
            else
            {
                Log($"outbox events retry count={missing} error=unacknowledged");
            }
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception error) when (IsClassified(error))
        {
            string reason = Reason(error);
            if (IsPermanent(error))
            {
                foreach (var row in batch)
                    Terminal(row.Item, reason);
                Log($"outbox events failed permanently count={batch.Count} error={reason}");
            }
            else
            {
                foreach (var row in batch)
                    Retry(row.Item, reason);
                Log($"outbox events retry count={batch.Count} error={reason}");
            }
        }
    }

    private bool ValidUploadPayload(OutboxUploadPayload payload, out string fullPath)
    {
        fullPath = "";
        if (string.IsNullOrWhiteSpace(payload.SessionId) || string.IsNullOrWhiteSpace(payload.PhotoId) ||
            string.IsNullOrWhiteSpace(payload.Path) || string.IsNullOrWhiteSpace(payload.ContentType))
            return false;
        if (payload.Kind is not ("photo" or "clip"))
            return false;
        if (payload.Kind == "photo" && !string.Equals(payload.ContentType, "image/jpeg", StringComparison.Ordinal) ||
            payload.Kind == "clip" && !string.Equals(payload.ContentType, "image/gif", StringComparison.Ordinal))
            return false;
        if (Path.IsPathRooted(payload.Path))
            return false;
        try
        {
            fullPath = Path.GetFullPath(payload.Path, root);
        }
        catch (Exception error) when (error is ArgumentException or NotSupportedException or PathTooLongException)
        {
            return false;
        }
        string prefix = root.EndsWith(Path.DirectorySeparatorChar) ? root : root + Path.DirectorySeparatorChar;
        var comparison = OperatingSystem.IsWindows() ? StringComparison.OrdinalIgnoreCase : StringComparison.Ordinal;
        return fullPath.StartsWith(prefix, comparison);
    }

    private bool TryParseEvent(OutboxItem item, out ParsedEvent parsed)
    {
        parsed = null!;
        try
        {
            using var document = JsonDocument.Parse(item.Payload);
            var rootElement = document.RootElement;
            if (rootElement.ValueKind != JsonValueKind.Object) return false;
            if (!rootElement.TryGetProperty("id", out var idElement) || idElement.ValueKind != JsonValueKind.String ||
                !rootElement.TryGetProperty("kind", out var kindElement) || kindElement.ValueKind != JsonValueKind.String ||
                !rootElement.TryGetProperty("at", out var atElement) || atElement.ValueKind != JsonValueKind.String)
                return false;
            string? id = idElement.GetString();
            string? kind = kindElement.GetString();
            if (string.IsNullOrWhiteSpace(id) || string.IsNullOrWhiteSpace(kind)) return false;
            DateTimeOffset at;
            try { at = atElement.GetDateTimeOffset(); }
            catch (FormatException) { return false; }
            string? sessionId = null;
            if (rootElement.TryGetProperty("session_id", out var sessionElement) &&
                sessionElement.ValueKind != JsonValueKind.Null)
            {
                if (sessionElement.ValueKind != JsonValueKind.String) return false;
                sessionId = sessionElement.GetString();
            }
            var data = new Dictionary<string, object>(StringComparer.Ordinal);
            if (rootElement.TryGetProperty("data", out var dataElement))
            {
                if (dataElement.ValueKind != JsonValueKind.Object) return false;
                foreach (var property in dataElement.EnumerateObject())
                    data[property.Name] = property.Value.Clone();
            }
            parsed = new ParsedEvent(item, new BoothEvent(id, kind, at, data, sessionId));
            return true;
        }
        catch (JsonException)
        {
            return false;
        }
    }

    private static int SerializedBatchBytes(IReadOnlyList<ParsedEvent> rows)
    {
        var events = new BoothEvent[rows.Count];
        for (int i = 0; i < rows.Count; i++) events[i] = rows[i].Event;
        return JsonSerializer.SerializeToUtf8Bytes(new BoothEventsRequest(events), EventJson).Length;
    }

    private static List<ParsedEvent> With(List<ParsedEvent> batch, ParsedEvent row)
    {
        var result = new List<ParsedEvent>(batch.Count + 1);
        result.AddRange(batch);
        result.Add(row);
        return result;
    }

    private void Terminal(OutboxItem item, string reason) =>
        store.CompleteOutbox(item.Id, Now(), "failed: " + reason, addAttempt: true);

    private void Retry(OutboxItem item, string reason)
    {
        int attempts = item.Attempts + 1;
        store.FailOutbox(item.Id, Now() + RetryDelaySeconds(attempts), reason);
    }

    public int RetryDelaySeconds(int attempts)
    {
        int exponent = Math.Clamp(attempts - 1, 0, 20);
        long max = Math.Min(RetryCapSeconds, (long)RetryBaseSeconds << exponent);
        return (int)random.NextInt64(0, max + 1);
    }

    private static bool IsClassified(Exception error) =>
        error is BoothApiException or BoothApiTransportException or BoothApiProtocolException
            or InvalidOperationException or IOException;

    private static bool IsPermanent(Exception error) =>
        error is BoothApiException api && (int)api.StatusCode is 400 or 409 or 410 or 413;

    private static string Reason(Exception error) => error switch
    {
        BoothApiException api => $"HTTP {(int)api.StatusCode}",
        BoothApiTransportException transport => transport.TimedOut ? "timeout" : "transport",
        BoothApiProtocolException => "invalid response",
        InvalidOperationException => "not enrolled",
        IOException => "read error",
        _ => "error"
    };

    private long Now() => clock.GetUtcNow().ToUnixTimeSeconds();

    private void Log(string message)
    {
        try { log?.Invoke(message); }
        catch (Exception)
        {
        }
    }

    private sealed record ParsedEvent(OutboxItem Item, BoothEvent Event);
}
