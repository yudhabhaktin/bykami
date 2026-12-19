using System.Text.Json;
using System.Text.Json.Serialization;
using System.Text;
using Bykami.Booth.Core.Cloud;

namespace Bykami.Booth.Core;

public sealed record OutboxItem(
    string Id,
    string Kind,
    string Payload,
    int Attempts,
    long? NextAt,
    long? SentAt,
    string? LastError);

public sealed record OutboxUploadPayload(
    [property: JsonPropertyName("session_id")] string SessionId,
    [property: JsonPropertyName("photo_id")] string PhotoId,
    [property: JsonPropertyName("kind")] string Kind,
    [property: JsonPropertyName("path")] string Path,
    [property: JsonPropertyName("content_type")] string ContentType,
    [property: JsonPropertyName("content_hash")]
    [property: JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    string? ContentHash = null,
    [property: JsonPropertyName("include_clips")]
    [property: JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingDefault)]
    bool IncludeClips = false,
    [property: JsonPropertyName("local_only")]
    [property: JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingDefault)]
    bool LocalOnly = false);

public sealed partial class Store
{
    private static readonly IReadOnlyDictionary<string, object> EmptyEventData =
        new Dictionary<string, object>(StringComparer.Ordinal);

    private static readonly JsonSerializerOptions OutboxJson = new()
    {
        Converters = { new Rfc3339DateTimeOffsetConverter() }
    };

    /// <summary>
    /// Production sessions/prints append telemetry events to the outbox.
    /// Development, self-test and portable store tests leave this off so no
    /// cloud-bound rows appear without an applied cloud configuration.
    /// </summary>
    public bool EventsEnabled { get; set; }

    public string EnqueueEvent(string kind, string? sessionId = null,
        IReadOnlyDictionary<string, object>? data = null, DateTimeOffset? at = null)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(kind);
        string id = "evt-" + Id();
        InsertEvent(id, kind, sessionId, data ?? EmptyEventData, at ?? clock.GetUtcNow());
        return id;
    }

    private void InsertEvent(string id, string kind, string? sessionId,
        IReadOnlyDictionary<string, object> data, DateTimeOffset at)
    {
        var payload = new BoothEvent(id, kind, at.ToUniversalTime(), data, sessionId);
        string json = JsonSerializer.Serialize(payload, OutboxJson);
        Execute("INSERT INTO outbox(id,kind,payload,created_at,attempts,next_at) VALUES($0,'event',$1,$2,0,$2)",
            id, json, Now);
    }

    /// <summary>
    /// Enqueues one upload unless an upload row for the same path or the same
    /// local photo/clip identity already exists (pending or already finished).
    /// Returns the new row id, or null when it was a duplicate.
    /// </summary>
    public string? EnqueueUpload(string sessionId, string photoId, string kind, string path,
        string contentType, string? contentHash = null)
    {
        string? id = null;
        Atomic(() => id = InsertUpload(sessionId, photoId, kind, path, contentType, contentHash));
        return id;
    }

    private string? InsertUpload(string sessionId, string photoId, string kind, string path,
        string contentType, string? contentHash, bool includeClips = false, bool localOnly = false)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(sessionId);
        ArgumentException.ThrowIfNullOrWhiteSpace(photoId);
        ArgumentException.ThrowIfNullOrWhiteSpace(path);
        ArgumentException.ThrowIfNullOrWhiteSpace(contentType);
        if (Path.IsPathRooted(path))
            throw new ArgumentException("Upload path must be relative to the data root.", nameof(path));
        if (kind is not ("photo" or "clip"))
            throw new ArgumentException("Upload kind must be photo or clip.", nameof(kind));
        if (kind == "photo" && !string.Equals(contentType, "image/jpeg", StringComparison.Ordinal) ||
            kind == "clip" && !string.Equals(contentType, "image/gif", StringComparison.Ordinal))
            throw new ArgumentException("Upload content type does not match its kind.", nameof(contentType));
        string json = JsonSerializer.Serialize(
            new OutboxUploadPayload(sessionId, photoId, kind, path, contentType, contentHash, includeClips, localOnly), OutboxJson);
        long existing = Number("""
            SELECT count(*) FROM outbox
            WHERE kind='upload' AND json_valid(payload) AND (
                json_extract(payload,'$.path')=$0 OR
                (json_extract(payload,'$.kind')=$1 AND
                 json_extract(payload,'$.photo_id')=$2 AND
                 json_extract(payload,'$.content_hash') IS $3))
            """, path, kind, photoId, contentHash);
        if (existing > 0)
        {
            if (includeClips)
                Execute("""
                    UPDATE outbox SET payload=json_set(payload,'$.include_clips',json('true'))
                    WHERE kind='upload' AND json_valid(payload) AND json_extract(payload,'$.kind')='photo'
                      AND json_extract(payload,'$.photo_id')=$0
                    """, photoId);
            return null;
        }
        string id = Id();
        Execute("INSERT INTO outbox(id,kind,payload,created_at,attempts,next_at) VALUES($0,'upload',$1,$2,0,$2)",
            id, json, Now);
        return id;
    }

    /// <summary>
    /// Enqueues the chosen photos' 2048 px derivatives and (when clips are
    /// enabled and rendered) their animated GIFs for one session. Returns the
    /// number of newly inserted upload rows.
    /// </summary>
    public int EnqueueDeliveryUploads(string sessionId, string root,
        IReadOnlyCollection<string> chosenPaths, bool includeClips, bool localOnly = false)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(sessionId);
        ArgumentNullException.ThrowIfNull(chosenPaths);
        ArgumentException.ThrowIfNullOrWhiteSpace(root);
        root = Path.GetFullPath(root);
        var comparison = OperatingSystem.IsWindows() ? StringComparer.OrdinalIgnoreCase : StringComparer.Ordinal;
        var chosen = new HashSet<string>(comparison);
        foreach (string path in chosenPaths)
        {
            if (string.IsNullOrWhiteSpace(path)) continue;
            chosen.Add(Path.GetFullPath(path, root));
        }
        if (chosen.Count == 0) return 0;
        int added = 0;
        var photoIds = new HashSet<string>(StringComparer.Ordinal);
        foreach (var row in Query("""
            SELECT id,content_hash,derived_path FROM photos
            WHERE session_id=$0 AND derived_path IS NOT NULL AND purged_at IS NULL
            ORDER BY captured_at,rowid
            """, r => (Id: r.GetString(0), Hash: r.GetString(1), Path: r.GetString(2)), sessionId))
        {
            if (!chosen.Contains(Path.GetFullPath(row.Path, root))) continue;
            photoIds.Add(row.Id);
            Atomic(() =>
            {
                if (InsertUpload(sessionId, row.Id, "photo", row.Path, "image/jpeg", row.Hash, includeClips, localOnly: localOnly) != null)
                    added++;
            });
        }
        if (!includeClips) return added;
        foreach (var row in Query("""
            SELECT c.photo_id,p.content_hash,c.gif_path FROM clips c
            JOIN photos p ON p.id=c.photo_id
            WHERE p.session_id=$0 AND c.gif_path IS NOT NULL AND c.purged_at IS NULL
            ORDER BY c.captured_at,c.rowid
            """, r => (Photo: r.GetString(0), Hash: r.GetString(1), Gif: r.GetString(2)), sessionId))
        {
            if (!photoIds.Contains(row.Photo)) continue;
            Atomic(() =>
            {
                if (InsertUpload(sessionId, row.Photo, "clip", row.Gif, "image/gif", row.Hash, localOnly: localOnly) != null)
                    added++;
            });
        }
        return added;
    }

    public List<OutboxItem> DueOutbox(string kind, long now, int limit = 1000) => Query("""
        SELECT id,kind,payload,attempts,next_at,sent_at,last_error FROM outbox
        WHERE kind=$0 AND sent_at IS NULL AND (next_at IS NULL OR next_at<=$1)
        ORDER BY created_at,rowid LIMIT $2
        """, r => new OutboxItem(
            r.GetString(0),
            r.GetString(1),
            r.GetString(2),
            r.GetInt32(3),
            r.IsDBNull(4) ? null : r.GetInt64(4),
            r.IsDBNull(5) ? null : r.GetInt64(5),
            r.IsDBNull(6) ? null : r.GetString(6)), kind, now, limit);

    public void CompleteOutbox(string id, long now, string? lastError = null, bool addAttempt = false) =>
        Execute("""
            UPDATE outbox SET sent_at=$1, last_error=$2, attempts=attempts+$3
            WHERE id=$0 AND sent_at IS NULL
            """, id, now, lastError, addAttempt ? 1 : 0);

    public void FailOutbox(string id, long nextAt, string lastError) =>
        Execute("""
            UPDATE outbox SET attempts=attempts+1, next_at=$1, last_error=$2
            WHERE id=$0 AND sent_at IS NULL
            """, id, nextAt, lastError);

    internal static string EventReason(string? reason)
    {
        if (string.IsNullOrWhiteSpace(reason)) return "error";
        var builder = new StringBuilder(Math.Min(reason.Length, 100));
        foreach (char c in reason.Trim())
        {
            if (builder.Length == 100) break;
            builder.Append(char.IsAsciiLetterOrDigit(c) || c is '_' or '.' or ':' or '+' or '-' ? c : '_');
        }
        string value = builder.ToString().Trim('_');
        return value.Length == 0 ? "error" : value;
    }
}
