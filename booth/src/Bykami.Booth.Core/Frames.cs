using System.Security.Cryptography;
using System.Text.Json;
using System.Text.Json.Serialization;
namespace Bykami.Booth.Core;

public sealed record Cell(
    [property: JsonPropertyName("x")] int X,
    [property: JsonPropertyName("y")] int Y,
    [property: JsonPropertyName("w")] int W,
    [property: JsonPropertyName("h")] int H);
public sealed record Frame(string Id, string Name, string Layout, Cell[] Cells, string Sha256, string? Group = null);
public sealed record FrameManifest(DateTimeOffset ServerTime, Frame[] Frames);

public static class Frames
{
    private static readonly JsonSerializerOptions Json = new() { PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower };
    public static bool SafeId(string? id) => id is { Length: > 0 and <= 100 } && id.All(c => char.IsAsciiLetterLower(c) || char.IsAsciiDigit(c) || c == '-');
    public static Dictionary<string, Frame> Merge(IEnumerable<Frame> builtin, IEnumerable<Frame> synced, IEnumerable<Frame> local)
        => builtin.Concat(synced).Concat(local).GroupBy(f => f.Id).ToDictionary(g => g.Key, g => g.Last());

    public static FrameManifest Parse(string json)
    {
        var manifest = JsonSerializer.Deserialize<FrameManifest>(json, Json);
        if (manifest?.Frames == null || manifest.ServerTime == default) throw new InvalidDataException("Missing manifest fields");
        HashSet<string> ids = [];
        foreach (var f in manifest.Frames)
        {
            if (f == null || !SafeId(f.Id) || !ids.Add(f.Id) || string.IsNullOrWhiteSpace(f.Name) ||
                f.Sha256 is not { Length: 64 } || !f.Sha256.All(char.IsAsciiHexDigitLower) ||
                f.Cells is not { Length: > 0 } || f.Layout is not ("strip2x6" or "4r" or "6x8"))
                throw new InvalidDataException("Invalid frame");
            var spec = PrintSpec.For(f.Layout switch { "4r" => Devices.Layout.FourR, "6x8" => Devices.Layout.SixByEight, _ => Devices.Layout.Strip2x6 });
            if (f.Cells.Any(c => c == null || c.X < 0 || c.Y < 0 || c.W <= 0 || c.H <= 0 || c.X > spec.Width - c.W || c.Y > spec.Height - c.H))
                throw new InvalidDataException("Invalid cell");
        }
        return manifest;
    }

    private static string Hash(byte[] bytes) => Convert.ToHexStringLower(SHA256.HashData(bytes));

    // Only the dedicated synced directory is swapped. Recover a power loss between renames.
    public static bool Sync(string directory, string json, Func<string, byte[]> download, DateTimeOffset now, Action? skewWarning = null)
    {
        var m = Parse(json);
        if ((now - m.ServerTime).Duration() > TimeSpan.FromHours(1)) skewWarning?.Invoke();
        var dir = Path.TrimEndingDirectorySeparator(Path.GetFullPath(directory));
        string previous = dir + ".previous";
        if (!Directory.Exists(dir) && Directory.Exists(previous)) Directory.Move(previous, dir);
        Directory.CreateDirectory(dir);
        var stage = dir + ".stage-" + Guid.NewGuid().ToString("N");
        Directory.CreateDirectory(stage);
        try
        {
            bool changed = Directory.GetDirectories(dir).Length != m.Frames.Length;
            foreach (var f in m.Frames)
            {
                var current = Path.Combine(dir, f.Id);
                var art = Path.Combine(current, "frame.png");
                var template = Path.Combine(current, "template.json");
                var body = JsonSerializer.Serialize(new { f.Name, f.Layout, overlay = "frame.png", f.Cells }, Json);
                byte[]? bytes = File.Exists(art) ? File.ReadAllBytes(art) : null;
                if (bytes == null || Hash(bytes) != f.Sha256)
                {
                    bytes = download(f.Id);
                    if (Hash(bytes) != f.Sha256) throw new InvalidDataException("Artwork hash mismatch");
                    changed = true;
                }
                changed |= !File.Exists(template) || File.ReadAllText(template) != body;
                var folder = Directory.CreateDirectory(Path.Combine(stage, f.Id)).FullName;
                File.WriteAllBytes(Path.Combine(folder, "frame.png"), bytes);
                File.WriteAllText(Path.Combine(folder, "template.json"), body);
            }
            if (!changed) return false;
            if (Directory.Exists(previous)) Directory.Delete(previous, true);
            Directory.Move(dir, previous);
            try { Directory.Move(stage, dir); }
            catch { Directory.Move(previous, dir); throw; }
            Directory.Delete(previous, true);
            return true;
        }
        finally { if (Directory.Exists(stage)) Directory.Delete(stage, true); }
    }
}
