namespace Bykami.Booth.Core;

public sealed partial class Store
{
    // Serialize the sweep with upload acknowledgements and path changes.
    public void Purge(string root, Action<Exception>? onError = null)
    {
        root = Path.GetFullPath(root);
        long cutoff = Now - 7 * 86400;
        var comparison = OperatingSystem.IsWindows() ? StringComparer.OrdinalIgnoreCase : StringComparer.Ordinal;
        var options = new EnumerationOptions { AttributesToSkip = FileAttributes.ReparsePoint };
        void Attempt(Action action)
        {
            try { action(); }
            catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or InvalidDataException)
            { onError?.Invoke(ex); }
        }
        lock (connection)
        {
            foreach (var row in Query("SELECT id,path FROM photos WHERE purged_at IS NULL AND ingested_at<=$0",
                r => (Id: r.GetString(0), File: r.GetString(1)), cutoff))
                Attempt(() =>
                {
                    var path = Path.GetFullPath(row.File, root);
                    var relative = Path.GetRelativePath(root, path).Replace('\\', '/');
                    if (!relative.StartsWith("sessions/", StringComparison.Ordinal) && !relative.StartsWith("unassigned/", StringComparison.Ordinal))
                        throw new InvalidDataException("Invalid original path");
                    try { File.Delete(path); } catch (DirectoryNotFoundException) { }
                    Execute("UPDATE photos SET purged_at=$1 WHERE id=$0", row.Id, Now);
                });

            // A linked derivative is potentially uploadable even before enqueue.
            // Clip uploads identify the local file by relative payload.path.
            var keep = Query("""
                SELECT derived_path FROM photos p
                WHERE derived_path IS NOT NULL AND uploaded_at IS NULL
                  AND NOT EXISTS (
                    SELECT 1 FROM outbox o WHERE o.kind='upload' AND o.sent_at IS NOT NULL
                    AND json_valid(o.payload) AND json_type(o.payload,'$.path')='text'
                    AND json_extract(o.payload,'$.path')=p.derived_path)
                UNION SELECT json_extract(payload,'$.path') FROM outbox
                WHERE kind='upload' AND sent_at IS NULL AND json_valid(payload) AND json_type(payload,'$.path')='text'
                """, r => Path.GetFullPath(r.GetString(0), root)).ToHashSet(comparison);

            void Sweep(string dir, bool files, bool prune)
            {
                if (!Directory.Exists(dir) || File.GetAttributes(dir).HasFlag(FileAttributes.ReparsePoint)) return;
                foreach (var child in Directory.GetDirectories(dir, "*", options))
                    Attempt(() => Sweep(child, files, true));
                if (files)
                    foreach (var file in Directory.GetFiles(dir, "*", options))
                        Attempt(() =>
                        {
                            if (!keep.Contains(file) && File.GetLastWriteTimeUtc(file) <= DateTimeOffset.FromUnixTimeSeconds(cutoff).UtcDateTime)
                                File.Delete(file);
                        });
                if (prune && !Directory.EnumerateFileSystemEntries(dir).Any()) Directory.Delete(dir);
            }
            foreach (string dir in new[] { "sessions", "derived", "sheets", "clips" })
                Attempt(() => Sweep(Path.Combine(root, dir), dir != "sessions", false));
            foreach (var clip in Query("SELECT id,dir,gif_path FROM clips WHERE purged_at IS NULL AND captured_at<=$0",
                r => (Id: r.GetString(0), Dir: r.GetString(1), Gif: r[2] as string), cutoff))
                if (!Directory.Exists(Path.Combine(root, clip.Dir)) && (clip.Gif == null || !File.Exists(Path.Combine(root, clip.Gif))))
                    Execute("UPDATE clips SET purged_at=$1 WHERE id=$0", clip.Id, Now);
        }
    }
}
