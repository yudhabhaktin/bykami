using System.Security.Cryptography;
namespace Bykami.Booth.Core;

public sealed class Ingest(Store db, string root, string? hotFolder = null)
{
    private readonly Dictionary<string, (long Size, DateTimeOffset Since)> seen = new();
    private static readonly TimeSpan Interval = TimeSpan.FromMilliseconds(500);
    public event Action<Exception>? Error;
    public event Action<string, Photo>? Landed;
    public async Task RunAsync(CancellationToken ct)
    {
        Recover();
        using var timer = new PeriodicTimer(Interval);
        do { Sweep(DateTimeOffset.UtcNow); } while (await timer.WaitForNextTickAsync(ct));
    }
    public int Sweep(DateTimeOffset now) => Scan(hotFolder ?? Path.Combine(root, "hot"), false, now);
    public int Recover() => Scan(Path.Combine(root, "sessions"), true, default) + Scan(Path.Combine(root, "unassigned"), true, default);

    private int Scan(string folder, bool recovering, DateTimeOffset now)
    {
        if (!Directory.Exists(folder))
        {
            if (!recovering) seen.Clear();
            return 0;
        }
        if (!recovering)
            foreach (var missing in seen.Keys.Where(path => !File.Exists(path)).ToArray())
                seen.Remove(missing);
        int count = 0;
        var options = new EnumerationOptions { RecurseSubdirectories = recovering, AttributesToSkip = FileAttributes.ReparsePoint };
        foreach (var file in Directory.EnumerateFiles(folder, "*", options).Order(StringComparer.Ordinal))
        {
            if (Path.GetExtension(file).ToLowerInvariant() is not (".jpg" or ".jpeg")) continue;
            try
            {
                var info = new FileInfo(file);
                if (!recovering)
                {
                    if (!seen.TryGetValue(file, out var last) || last.Size != info.Length)
                    {
                        seen[file] = (info.Length, now);
                        continue;
                    }
                    if (now - last.Since < Interval) continue;
                }
                if (Adopt(info, recovering)) count++;
                if (!File.Exists(file)) seen.Remove(file);
            }
            catch (Exception e) when (e is IOException or InvalidDataException or UnauthorizedAccessException or Microsoft.Data.Sqlite.SqliteException)
            {
                Error?.Invoke(e);
            }
        }
        return count;
    }

    private bool Adopt(FileInfo file, bool recovering)
    {
        long captured = new DateTimeOffset(file.LastWriteTimeUtc).ToUnixTimeSeconds();
        string hash;
        int width, height;
        using (var stream = file.Open(FileMode.Open, FileAccess.Read, FileShare.Read))
        {
            if (stream.Length < 4 || stream.Length != file.Length) return false;
            stream.Seek(-2, SeekOrigin.End);
            if (stream.ReadByte() != 255 || stream.ReadByte() != 217) return false;
            stream.Position = 0;
            hash = Convert.ToHexStringLower(SHA256.HashData(stream));
            stream.Position = 0;
            (width, height) = Dimensions(stream);
        }
        var held = db.Query("SELECT path,purged_at IS NOT NULL FROM photos WHERE content_hash=$0",
            r => (Path: r.GetString(0), Purged: r.GetBoolean(1)), hash).SingleOrDefault();
        if (held.Path != null)
        {
            if (!recovering && (held.Purged || File.Exists(Path.Combine(root, held.Path)))) file.Delete();
            return false;
        }
        string? session = recovering ? file.Directory!.Name == "unassigned" ? null : file.Directory.Name : db.Attribute(captured);
        string path = file.FullName;
        long size = file.Length;
        if (!recovering)
        {
            string dir = session == null ? "unassigned" : Path.Combine("sessions", session);
            Directory.CreateDirectory(Path.Combine(root, dir));
            path = Path.Combine(root, dir, $"{captured}-{hash[..12]}{file.Extension}");
            File.Move(file.FullName, path);
        }
        var photo = new Photo(session, hash, Path.GetRelativePath(root, path).Replace(Path.DirectorySeparatorChar, '/'), size, width, height, captured);
        if (!db.Record(photo)) return false;
        if (!recovering) Landed?.Invoke(file.Name, photo);
        return true;
    }

    // Read the JPEG frame header only. Skip EXIF and other length-prefixed segments.
    private static (int Width, int Height) Dimensions(Stream stream)
    {
        int Byte() => stream.ReadByte() is >= 0 and var b ? b : throw new EndOfStreamException();
        int Word() => Byte() * 256 + Byte();
        if (Word() != 0xffd8) throw new InvalidDataException();
        while (Byte() == 255)
        {
            int marker;
            do { marker = Byte(); } while (marker == 255);
            if (marker is 0xda or 0xd9) break;
            int length = Word();
            if (length < 2 || stream.Position + length - 2 > stream.Length) break;
            if (marker is 0xc0 or 0xc1 or 0xc2)
            {
                if (length < 11) break;
                Byte();
                int h = Word(), w = Word(), components = Byte();
                if (w > 0 && h > 0 && components > 0 && length == 8 + 3 * components) return (w, h);
                break;
            }
            stream.Seek(length - 2, SeekOrigin.Current);
        }
        throw new InvalidDataException("Missing JPEG frame header");
    }
}
