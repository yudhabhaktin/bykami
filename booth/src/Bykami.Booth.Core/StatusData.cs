namespace Bykami.Booth.Core;

public sealed partial class Store
{
    public int PendingOutbox => (int)Math.Clamp(
        Number("SELECT count(*) FROM outbox WHERE sent_at IS NULL AND lower(kind)<>'upload'"), 0, int.MaxValue);

    public int PendingUploads => (int)Math.Clamp(
        Number("SELECT count(*) FROM outbox WHERE sent_at IS NULL AND lower(kind)='upload'"), 0, int.MaxValue);

    public int PendingPrintJobs => (int)Math.Clamp(
        Number("SELECT count(*) FROM print_jobs WHERE state IN ('queued','printing')"), 0, int.MaxValue);

    public string IntegrityCheck()
    {
        var rows = Query("PRAGMA integrity_check", r => r.GetString(0));
        return rows.Count == 1 && rows[0] == "ok" ? "ok" : (rows.Count == 0 ? "unknown" : rows[0]);
    }

    public IReadOnlyDictionary<string, long> DiagnosticsCounts()
    {
        string[] tables =
        [
            "sessions", "photos", "payments", "print_jobs", "media_entries",
            "clips", "sheet_clips", "config_snapshots", "outbox", "commands_seen", "sessions_ui"
        ];
        var counts = new SortedDictionary<string, long>(StringComparer.Ordinal);
        foreach (string table in tables) counts[table] = Number($"SELECT count(*) FROM {table}");
        return counts;
    }
}
