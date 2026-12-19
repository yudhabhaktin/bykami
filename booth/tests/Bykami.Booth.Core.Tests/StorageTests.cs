global using Xunit;
global using Bykami.Booth.Core;
global using Microsoft.Data.Sqlite;

public sealed class Clock : TimeProvider
{
    public long Seconds = 1700000000;
    public override DateTimeOffset GetUtcNow() => DateTimeOffset.FromUnixTimeSeconds(Seconds);
}

public abstract class Fixture : IDisposable
{
    protected readonly string Root = Directory.CreateTempSubdirectory().FullName;
    protected readonly Clock Time = new();
    protected Store Db { get; }
    protected string PathOf(string file) => Path.GetFullPath(file, Root);
    protected Fixture() => Db = Store.Open(PathOf("booth.db"), Time);
    public void Dispose()
    {
        Db.Dispose();
        Directory.Delete(Root, true);
    }
}

public class StorageTests : Fixture
{
    [Fact]
    public void Parity()
    {
        DirectoryInfo? repo = new(AppContext.BaseDirectory);
        const string go = "agent/internal/store/migrations";
        while (repo != null && !Directory.Exists(Path.Combine(repo.FullName, go))) repo = repo.Parent;
        Assert.NotNull(repo);
        using var reference = new SqliteConnection($"Data Source={PathOf("reference.db")};Pooling=False");
        reference.Open();
        using var cmd = reference.CreateCommand();
        const string dump = "SELECT type||':'||name||':'||sql FROM sqlite_master WHERE name NOT GLOB 'sqlite_*' AND name!='schema_migrations' ORDER BY type,name";
        List<string> Dump()
        {
            cmd.CommandText = dump;
            using var rows = cmd.ExecuteReader();
            var result = new List<string>();
            while (rows.Read()) result.Add(rows.GetString(0));
            return result;
        }
        var native = Path.Combine(repo.FullName, "booth/src/Bykami.Booth.Core/Migrations");
        foreach (var file in Directory.GetFiles(Path.Combine(repo.FullName, go), "*.sql").Order(StringComparer.Ordinal))
        {
            using var embedded = typeof(Store).Assembly.GetManifestResourceStream(Path.GetFileName(file))!;
            using var bytes = new MemoryStream();
            embedded.CopyTo(bytes);
            Assert.Equal(File.ReadAllBytes(file), bytes.ToArray());
            cmd.CommandText = File.ReadAllText(file);
            cmd.ExecuteNonQuery();
        }
        Assert.Equal(6, Db.Number("SELECT count(*) FROM schema_migrations WHERE name GLOB 'migrations/0*.sql'"));
        var legacy = Dump();
        foreach (var file in Directory.GetFiles(native, "1*.sql").Order(StringComparer.Ordinal))
        {
            cmd.CommandText = File.ReadAllText(file);
            cmd.ExecuteNonQuery();
        }
        var actual = Db.Query(dump, r => r.GetString(0));
        Assert.Equal(Dump(), actual);
        Assert.Equal(legacy, actual.Where(x => !new[] { "config_snapshots", "outbox", "commands_seen", "sessions_ui" }.Contains(x.Split(':')[1]))
            .Select(x => x.Replace(", spool_job_id INTEGER, queue TEXT", "")));
    }

    [Fact]
    public void Reopen()
    {
        Assert.Equal("wal", Db.Text("PRAGMA journal_mode"));
        Assert.Equal(1, Db.Number("PRAGMA synchronous"));
        Assert.Equal(1, Db.Number("PRAGMA foreign_keys"));
        Assert.Equal(5000, Db.Number("PRAGMA busy_timeout"));
        Db.Execute("UPDATE schema_migrations SET applied_at=1");
        Db.Dispose();
        using var reopened = Store.Open(PathOf("booth.db"));
        Assert.Equal(11, reopened.Number("SELECT count(*) FROM schema_migrations WHERE applied_at=1"));
        Assert.False(Directory.Exists(PathOf("backups")));
    }

    [Fact]
    public void BackupPrecedesMigration()
    {
        Db.Dispose();
        for (int i = 0; i < 4; i++)
        {
            using (var old = new SqliteConnection($"Data Source={PathOf("booth.db")};Pooling=False"))
            {
                old.Open();
                using var cmd = old.CreateCommand();
                cmd.CommandText = "DROP TABLE sessions_ui; DELETE FROM schema_migrations WHERE name LIKE 'migrations/1005%'";
                cmd.ExecuteNonQuery();
            }
            using var upgraded = Store.Open(PathOf("booth.db"));
            Assert.Equal(11, upgraded.Number("SELECT count(*) FROM schema_migrations"));
        }
        var backups = Directory.GetFiles(PathOf("backups"));
        Assert.Equal(3, backups.Length);
        foreach (var backup in backups)
        {
            using var prior = new SqliteConnection($"Data Source={backup};Pooling=False");
            prior.Open();
            using var cmd = prior.CreateCommand();
            cmd.CommandText = "SELECT count(*) FROM schema_migrations";
            Assert.Equal(10L, cmd.ExecuteScalar());
        }
    }
}
