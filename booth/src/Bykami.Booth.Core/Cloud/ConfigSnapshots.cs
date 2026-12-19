using Microsoft.Data.Sqlite;

namespace Bykami.Booth.Core;

public sealed record ConfigSnapshot(int Version, string Body, DateTimeOffset FetchedAt, DateTimeOffset? AppliedAt);

public sealed partial class Store
{
    public void SaveSnapshot(int version, string body, DateTimeOffset fetchedAt)
    {
        if (version < 0) throw new ArgumentOutOfRangeException(nameof(version));
        ArgumentException.ThrowIfNullOrWhiteSpace(body);
        Execute("""
            INSERT INTO config_snapshots(version, body, fetched_at) VALUES($0, $1, $2)
            ON CONFLICT(version) DO UPDATE SET body=excluded.body, fetched_at=excluded.fetched_at
            """, version, body, fetchedAt.ToUnixTimeSeconds());
    }

    public void MarkApplied(int version, DateTimeOffset at)
    {
        if (version < 0) throw new ArgumentOutOfRangeException(nameof(version));
        if (Execute("UPDATE config_snapshots SET applied_at=$1 WHERE version=$0",
                version, at.ToUnixTimeSeconds()) == 0)
            throw new KeyNotFoundException($"Config snapshot {version} does not exist.");
    }

    public int? AppliedVersion => AppliedSnapshot?.Version;

    public ConfigSnapshot? AppliedSnapshot => First("""
        SELECT version, body, fetched_at, applied_at FROM config_snapshots
        WHERE applied_at IS NOT NULL ORDER BY version DESC LIMIT 1
        """);

    public ConfigSnapshot? LatestSnapshot => First("""
        SELECT version, body, fetched_at, applied_at FROM config_snapshots
        ORDER BY version DESC LIMIT 1
        """);

    public ConfigSnapshot? Snapshot(int version) => First("""
        SELECT version, body, fetched_at, applied_at FROM config_snapshots WHERE version=$0
        """, version);

    private ConfigSnapshot? First(string sql, params object?[] args)
    {
        var rows = Query(sql, MapSnapshot, args);
        return rows.Count == 0 ? null : rows[0];
    }

    private static ConfigSnapshot MapSnapshot(SqliteDataReader reader) => new(
        reader.GetInt32(0),
        reader.GetString(1),
        DateTimeOffset.FromUnixTimeSeconds(reader.GetInt64(2)),
        reader.IsDBNull(3) ? null : DateTimeOffset.FromUnixTimeSeconds(reader.GetInt64(3)));
}
