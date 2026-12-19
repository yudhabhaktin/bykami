namespace Bykami.Booth.Core;

public sealed record Clip(string Id, string PhotoId, string? SessionId, string Dir, int Frames,
    long CapturedAt, string? GifPath, long? GifAt, long? PurgedAt)
{
    public static string DirFor(string? session, string photoId) => $"clips/{session ?? "unassigned"}/{photoId}";
}

public sealed partial class Store
{
    public string? PhotoId(string hash) => Text("SELECT id FROM photos WHERE content_hash=$0", hash);

    public bool Record(string photoId, string? sessionId, string dir, int frames, long capturedAt) =>
        Execute("""
            INSERT INTO clips(id,photo_id,session_id,dir,frames,captured_at)
            VALUES($0,$1,$2,$3,$4,$5) ON CONFLICT(photo_id) DO NOTHING
            """, Id(), photoId, sessionId, dir, frames, capturedAt) == 1;

    private List<Clip> Clips(string where, object arg) => Query("""
        SELECT id,photo_id,session_id,dir,frames,captured_at,gif_path,gif_at,purged_at FROM clips WHERE
        """ + " " + where, r => new Clip(r.GetString(0), r.GetString(1), r[2] as string, r.GetString(3),
            r.GetInt32(4), r.GetInt64(5), r[6] as string, r[7] as long?, r[8] as long?), arg);

    public Clip? ByPhoto(string photoId) => Clips("photo_id=$0", photoId).SingleOrDefault();
    public List<Clip> Rendered(string sessionId) =>
        Clips("session_id=$0 AND gif_path IS NOT NULL AND purged_at IS NULL", sessionId);
    public List<Clip> Unrendered(int limit) =>
        Clips("gif_path IS NULL AND purged_at IS NULL ORDER BY captured_at,rowid LIMIT $0", limit);

    public void SetGif(string id, string gifPath, long at)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(gifPath);
        Atomic(() =>
        {
            if (Execute("UPDATE clips SET gif_path=$1,gif_at=$2 WHERE id=$0 AND purged_at IS NULL",
                id, gifPath, at) == 0) return;

            // Delivery scans after saving its choice. If it ran first, finish the pair here,
            // even if the photo upload has already been acknowledged.
            foreach (var row in Query("""
                SELECT p.session_id,p.id,p.content_hash,coalesce(json_extract(payload,'$.local_only'),0)
                FROM clips c JOIN photos p ON c.photo_id=p.id JOIN outbox ON kind='upload' AND json_valid(payload)
                    AND json_extract(payload,'$.kind')='photo' AND json_extract(payload,'$.photo_id')=p.id
                    AND json_extract(payload,'$.include_clips')=1 WHERE c.id=$0
                """, r => (Session: r.GetString(0), Photo: r.GetString(1), Hash: r.GetString(2), Local: r.GetBoolean(3)), id))
                InsertUpload(row.Session, row.Photo, "clip", gifPath, "image/gif", row.Hash, localOnly: row.Local);
        });
    }
}
