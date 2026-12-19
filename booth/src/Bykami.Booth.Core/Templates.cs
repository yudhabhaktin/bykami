using System.Text.Json;
using System.Text.Json.Serialization;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Core;

/// <summary>
/// One template folder loaded from disk or embedded in the binary. The open
/// delegate keeps the source (embedded resource or file directory) opaque to
/// callers; ids follow the directory name.
/// </summary>
public sealed record TemplateEntry(
    string Id,
    string Name,
    string Layout,
    Cell[] Cells,
    string? Background,
    string? Overlay,
    Func<string, Stream> Open)
{
    public Stream OpenAsset(string kind)
    {
        var name = kind switch { "background" => Background, "overlay" => Overlay, _ => null };
        if (string.IsNullOrEmpty(name)) throw new FileNotFoundException(kind);
        if (name.Contains('\\') || name.Contains(':') ||
            name.Split('/').Any(s => s is "" or "." or ".." || s.EndsWith(' ') || s.EndsWith('.')) ||
            Path.GetExtension(name).ToLowerInvariant() is not (".png" or ".jpg" or ".jpeg"))
            throw new InvalidDataException("Invalid template asset");
        return Open(name);
    }
}

/// <summary>
/// Loads template folders and merges the three sources in the order
/// <c>built-in &lt; synced &lt; local</c>. A folder with a broken manifest or
/// missing fields is reported through the log callback and skipped so one bad
/// design never hides the rest.
/// </summary>
public static class TemplateCatalog
{
    private static readonly JsonSerializerOptions Strict = new()
    {
        PropertyNameCaseInsensitive = true,
        UnmappedMemberHandling = JsonUnmappedMemberHandling.Disallow
    };

    private sealed class Manifest
    {
        public required string Name { get; init; }
        public required string Layout { get; init; }
        public required Cell[] Cells { get; init; }
        public string? Background { get; init; }
        public string? Overlay { get; init; }
    }

    public static TemplateEntry LoadEntry(string id, Func<string, Stream> open)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(id);
        ArgumentNullException.ThrowIfNull(open);
        using var stream = open("template.json");
        var manifest = JsonSerializer.Deserialize<Manifest>(stream, Strict) ?? throw new InvalidDataException();
        var size = SpecFor(manifest.Layout);
        if (string.IsNullOrEmpty(manifest.Name) || manifest.Cells is not { Length: > 0 } ||
            manifest.Cells.Any(c => c == null || c.W <= 0 || c.H <= 0 || c.X < 0 || c.Y < 0 ||
                c.X > size.Width - c.W || c.Y > size.Height - c.H))
            throw new InvalidDataException($"Invalid template {id}");
        return new TemplateEntry(id, manifest.Name, manifest.Layout, manifest.Cells,
            manifest.Background, manifest.Overlay, open);
    }

    public static IReadOnlyList<TemplateEntry> LoadDirectory(string? directory, Action<string>? log = null)
    {
        var entries = new List<TemplateEntry>();
        if (string.IsNullOrWhiteSpace(directory) || !Directory.Exists(directory)) return entries;
        foreach (string folder in Directory.GetDirectories(directory).Order(StringComparer.Ordinal))
        {
            string id = Path.GetFileName(folder);
            try
            {
                entries.Add(LoadEntry(id, name => File.OpenRead(Path.Combine(folder, name))));
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException or
                InvalidDataException or JsonException or NotSupportedException or ArgumentException)
            {
                log?.Invoke($"template {id} di {directory} dilewati: {error.Message}");
            }
        }
        return entries;
    }

    public static IReadOnlyList<TemplateEntry> Load(
        IEnumerable<TemplateEntry> builtin,
        string? syncedDirectory,
        string? localDirectory,
        Action<string>? log = null)
        => Merge(builtin, LoadDirectory(syncedDirectory, log), LoadDirectory(localDirectory, log));

    /// <summary>
    /// Dedupes by id with later layers overriding earlier ones, matching
    /// <see cref="Frames.Merge"/> precedence (built-in &lt; synced &lt; local).
    /// </summary>
    public static IReadOnlyList<TemplateEntry> Merge(params IEnumerable<TemplateEntry>[] layers)
    {
        ArgumentNullException.ThrowIfNull(layers);
        var result = new List<TemplateEntry>();
        var positions = new Dictionary<string, int>(StringComparer.Ordinal);
        foreach (var layer in layers)
        {
            ArgumentNullException.ThrowIfNull(layer);
            foreach (var entry in layer)
            {
                if (positions.TryGetValue(entry.Id, out int at)) result[at] = entry;
                else
                {
                    positions[entry.Id] = result.Count;
                    result.Add(entry);
                }
            }
        }
        return result;
    }

    private static PrintSpec SpecFor(string layout) => PrintSpec.For(layout switch
    {
        "4r" => Layout.FourR,
        "strip2x6" => Layout.Strip2x6,
        "6x8" => Layout.SixByEight,
        _ => throw new InvalidDataException("Unknown layout")
    });
}
