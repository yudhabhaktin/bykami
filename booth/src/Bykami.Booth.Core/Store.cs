using Microsoft.Data.Sqlite;

namespace Bykami.Booth.Core;

public sealed partial class Store : IDisposable
{
    private readonly SqliteConnection connection;
    private readonly TimeProvider clock;
    private SqliteTransaction? transaction;
    private long Now => clock.GetUtcNow().ToUnixTimeSeconds();
    private static string Id() => Convert.ToHexStringLower(System.Security.Cryptography.RandomNumberGenerator.GetBytes(16));

    private Store(string path, TimeProvider clock)
    {
        this.clock = clock;
        connection = new(new SqliteConnectionStringBuilder { DataSource = path, Pooling = false, DefaultTimeout = 5 }.ToString());
    }

    public static Store Open(string path, TimeProvider? clock = null, bool enableWal = true,
        bool backupBeforeMigrate = true)
    {
        path = Path.GetFullPath(path);
        Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        bool existing = File.Exists(path);
        var store = new Store(path, clock ?? TimeProvider.System);
        try
        {
            store.connection.Open();
            store.Execute(enableWal
                ? "PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;"
                : "PRAGMA journal_mode=DELETE; PRAGMA synchronous=NORMAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;");
            store.Migrate(existing && backupBeforeMigrate ? Path.GetDirectoryName(path) : null);
            return store;
        }
        catch { store.Dispose(); throw; }
    }

    private void Migrate(string? root)
    {
        var assembly = typeof(Store).Assembly;
        var names = assembly.GetManifestResourceNames().Where(n => n.EndsWith(".sql", StringComparison.Ordinal)).Order(StringComparer.Ordinal);
        var applied = Number("SELECT count(*) FROM sqlite_master WHERE name='schema_migrations'") == 0
            ? [] : Query("SELECT name FROM schema_migrations", r => Path.GetFileName(r.GetString(0)));
        var pending = names.Except(applied).ToArray();
        if (pending.Length == 0) return;
        if (root != null)
        {
            var dir = Directory.CreateDirectory(Path.Combine(root, "backups"));
            Execute("VACUUM INTO $0", Path.Combine(dir.FullName, $"booth-pre-{pending[0]}-{DateTime.UtcNow.Ticks}-{Id()}.db"));
            foreach (var old in dir.GetFiles("booth-pre-*.db").OrderByDescending(f => f.LastWriteTimeUtc).Skip(3))
                old.Delete();
        }
        foreach (var name in pending)
        {
            using var reader = new StreamReader(assembly.GetManifestResourceStream(name)!);
            Atomic(() =>
            {
                Execute("CREATE TABLE IF NOT EXISTS schema_migrations(name TEXT PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT");
                Execute(reader.ReadToEnd());
                Execute("INSERT INTO schema_migrations VALUES ($0, unixepoch())", "migrations/" + name);
            });
        }
    }

    private void Atomic(Action action)
    {
        lock (connection)
        {
            using var tx = connection.BeginTransaction();
            transaction = tx;
            try { action(); tx.Commit(); }
            finally { transaction = null; }
        }
    }

    private T Run<T>(string sql, Func<SqliteCommand, T> read, object?[] args)
    {
        lock (connection)
        {
            using var cmd = connection.CreateCommand();
            cmd.Transaction = transaction;
            cmd.CommandText = sql;
            for (int i = 0; i < args.Length; i++) cmd.Parameters.AddWithValue("$" + i, args[i] ?? DBNull.Value);
            return read(cmd);
        }
    }

    internal int Execute(string sql, params object?[] args) => Run(sql, c => c.ExecuteNonQuery(), args);
    internal long Number(string sql, params object?[] args) => Run(sql, c => Convert.ToInt64(c.ExecuteScalar()), args);
    internal string? Text(string sql, params object?[] args) => Run(sql, c => c.ExecuteScalar() as string, args);
    internal List<T> Query<T>(string sql, Func<SqliteDataReader, T> map, params object?[] args) =>
        Run(sql, c =>
        {
            using var reader = c.ExecuteReader();
            var rows = new List<T>();
            while (reader.Read()) rows.Add(map(reader));
            return rows;
        }, args);

    public void Dispose() => connection.Dispose();
}
