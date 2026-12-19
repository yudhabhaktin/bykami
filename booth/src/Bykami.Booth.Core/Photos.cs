namespace Bykami.Booth.Core;

public sealed record Photo(string? Session, string Hash, string Path, long Bytes, int Width, int Height, long Captured, string Source = "hotfolder");

public sealed partial class Store
{
    public bool Record(Photo p) => Execute("""
        INSERT INTO photos(id,session_id,content_hash,path,bytes,width,height,source,captured_at,ingested_at)
        VALUES($0,$1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(content_hash) DO NOTHING
        """, Id(), p.Session, p.Hash, p.Path, p.Bytes, p.Width, p.Height, p.Source, p.Captured, Now) == 1;
    public List<Photo> Photos(string? session) => Query("""
        SELECT session_id,content_hash,path,bytes,width,height,captured_at,source FROM photos
        WHERE session_id IS $0 ORDER BY captured_at,rowid
        """, r => new Photo(r[0] as string, r.GetString(1), r.GetString(2), r.GetInt64(3), r.GetInt32(4), r.GetInt32(5), r.GetInt64(6), r.GetString(7)), session);
    public void SetDerived(string hash, string path) =>
        Execute("UPDATE photos SET derived_path=$1,derived_at=$2,uploaded_at=NULL WHERE content_hash=$0", hash, path, Now);
    public void AcknowledgeUpload(string hash) =>
        Execute("UPDATE photos SET uploaded_at=$1 WHERE content_hash=$0 AND derived_path IS NOT NULL", hash, Now);
}
