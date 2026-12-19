namespace Bykami.Booth.Core;

public sealed partial class Store
{
    public List<Photo> PendingDerivatives(int limit = 8) => Query("""
        SELECT session_id,content_hash,path,bytes,width,height,captured_at,source FROM photos
        WHERE derived_path IS NULL AND purged_at IS NULL ORDER BY rowid DESC LIMIT $0
        """, r => new Photo(r[0] as string, r.GetString(1), r.GetString(2), r.GetInt64(3), r.GetInt32(4),
            r.GetInt32(5), r.GetInt64(6), r.GetString(7)), limit);

    public string? DerivedPath(string session, string hash) => Text("""
        SELECT derived_path FROM photos WHERE session_id=$0 AND content_hash=$1 AND purged_at IS NULL
        """, session, hash);
}
