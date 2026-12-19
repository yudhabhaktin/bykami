using System.ComponentModel;
using System.Globalization;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.Json;

namespace Bykami.Booth.Core;

/// <summary>Stages persisted in state/update.json (plan §8.6).</summary>
public static class UpdateStages
{
    public const string Idle = "idle";
    public const string Downloading = "downloading";
    public const string Verifying = "verifying";
    public const string AwaitingIdle = "awaiting_idle";
    public const string Swapping = "swapping";
    public const string RolledBack = "rolled_back";

    public static IReadOnlyList<string> All { get; } = [Idle, Downloading, Verifying, AwaitingIdle, Swapping, RolledBack];

    internal static bool IsKnown(string? value) => value is Idle or Downloading or Verifying or AwaitingIdle or Swapping or RolledBack;
}

/// <summary>
/// The Supervisor updater state persisted at <c>%ProgramData%\Bykami\booth\state\update.json</c>
/// (plan §8.6): current/previous/pending versions, boot attempts, the bad list,
/// the signed secure floor, stage, stage timestamp and last error.
/// </summary>
public sealed record UpdateState
{
    public required string Current { get; init; }
    public string? Previous { get; init; }
    public string? Pending { get; init; }
    public int Attempts { get; init; }
    public IReadOnlyList<string> Bad { get; init; } = [];
    public string? Floor { get; init; }
    public string Stage { get; init; } = UpdateStages.Idle;
    public DateTimeOffset? Since { get; init; }
    public string? LastError { get; init; }

    public void Validate()
    {
        if (!Updates.IsCanonicalVersion(Current))
            throw new InvalidDataException("Update state current must be major.minor.patch.");
        if (Previous is not null && !Updates.IsCanonicalVersion(Previous))
            throw new InvalidDataException("Update state previous must be major.minor.patch.");
        if (Pending is not null && !Updates.IsCanonicalVersion(Pending))
            throw new InvalidDataException("Update state pending must be major.minor.patch.");
        if (Floor is not null && !Updates.IsCanonicalVersion(Floor))
            throw new InvalidDataException("Update state floor must be major.minor.patch.");
        if (Attempts < 0)
            throw new InvalidDataException("Update state attempts must not be negative.");
        if (Bad is null)
            throw new InvalidDataException("Update state bad list is required.");
        foreach (string version in Bad)
        {
            if (!Updates.IsCanonicalVersion(version))
                throw new InvalidDataException("Update state bad entries must be major.minor.patch.");
        }
        if (!UpdateStages.IsKnown(Stage))
            throw new InvalidDataException("Update state stage is unknown.");
    }
}

/// <summary>
/// Atomic load/save for <c>update.json</c> and the <c>current-version</c>
/// pointer. Writes go to a temp file in the same directory, flush to disk and
/// replace the target (MoveFileExW with WRITE_THROUGH on Windows), matching the
/// Launcher conventions.
/// </summary>
public static class UpdateStateStore
{
    private const uint MoveFileReplaceExisting = 0x00000001;
    private const uint MoveFileWriteThrough = 0x00000008;

    public static string UpdateStatePath(string root) => Path.Combine(root, "state", "update.json");

    public static string CurrentVersionPath(string root) => Path.Combine(root, "state", "current-version");

    /// <summary>Loads and validates update.json. Returns null when the file does not exist.</summary>
    public static UpdateState? Load(string path)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(path);
        if (!File.Exists(path)) return null;
        string json;
        try
        {
            json = File.ReadAllText(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            throw new InvalidDataException($"cannot read update state {path}: {error.Message}", error);
        }
        return Parse(json);
    }

    public static UpdateState Parse(string json)
    {
        if (string.IsNullOrWhiteSpace(json))
            throw new InvalidDataException("Update state is empty.");
        JsonDocument document;
        try
        {
            document = JsonDocument.Parse(json, new JsonDocumentOptions
            {
                AllowDuplicateProperties = false,
                CommentHandling = JsonCommentHandling.Disallow,
                AllowTrailingCommas = false
            });
        }
        catch (JsonException error)
        {
            throw new InvalidDataException("Update state is not valid JSON.", error);
        }
        using (document)
        {
            JsonElement root = document.RootElement;
            if (root.ValueKind != JsonValueKind.Object)
                throw new InvalidDataException("Update state must be a JSON object.");
            if (!root.TryGetProperty("current", out JsonElement currentElement) ||
                currentElement.ValueKind != JsonValueKind.String ||
                !Updates.IsCanonicalVersion(currentElement.GetString()))
                throw new InvalidDataException("Update state current must be major.minor.patch.");
            string current = currentElement.GetString()!;
            string? previous = OptionalVersion(root, "previous");
            string? pending = OptionalVersion(root, "pending");
            string? floor = OptionalVersion(root, "floor");
            int attempts = OptionalAttempts(root);
            IReadOnlyList<string> bad = ParseBad(root);
            if (!root.TryGetProperty("stage", out JsonElement stageElement) ||
                stageElement.ValueKind != JsonValueKind.String ||
                !UpdateStages.IsKnown(stageElement.GetString()))
                throw new InvalidDataException("Update state stage is unknown.");
            string stage = stageElement.GetString()!;
            DateTimeOffset? since = OptionalTimestamp(root, "since");
            string? lastError = OptionalString(root, "last_error");
            var state = new UpdateState
            {
                Current = current,
                Previous = previous,
                Pending = pending,
                Attempts = attempts,
                Bad = bad,
                Floor = floor,
                Stage = stage,
                Since = since,
                LastError = lastError
            };
            state.Validate();
            return state;
        }
    }

    public static void Save(string path, UpdateState state)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(path);
        ArgumentNullException.ThrowIfNull(state);
        state.Validate();
        AtomicWriteAllText(path, Serialize(state));
    }

    public static string Serialize(UpdateState state)
    {
        ArgumentNullException.ThrowIfNull(state);
        state.Validate();
        using var stream = new MemoryStream();
        using (var writer = new Utf8JsonWriter(stream))
        {
            writer.WriteStartObject();
            writer.WriteString("current", state.Current);
            WriteNullableString(writer, "previous", state.Previous);
            WriteNullableString(writer, "pending", state.Pending);
            writer.WriteNumber("attempts", state.Attempts);
            writer.WriteStartArray("bad");
            foreach (string version in state.Bad) writer.WriteStringValue(version);
            writer.WriteEndArray();
            WriteNullableString(writer, "floor", state.Floor);
            writer.WriteString("stage", state.Stage);
            if (state.Since is { } since)
                writer.WriteString("since", since.ToUniversalTime().UtcDateTime
                    .ToString("yyyy-MM-dd'T'HH:mm:ss.FFFFFFF'Z'", CultureInfo.InvariantCulture));
            else
                writer.WriteNull("since");
            WriteNullableString(writer, "last_error", state.LastError);
            writer.WriteEndObject();
        }
        return Encoding.UTF8.GetString(stream.ToArray());
    }

    /// <summary>
    /// Reads state/current-version. Returns null when the file does not exist;
    /// throws <see cref="InvalidDataException"/> when it is unreadable or not
    /// strict canonical major.minor.patch.
    /// </summary>
    public static string? ReadCurrentVersion(string root)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(root);
        string path = CurrentVersionPath(root);
        if (!File.Exists(path)) return null;
        string text;
        try
        {
            text = File.ReadAllText(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            throw new InvalidDataException($"cannot read current version file {path}: {error.Message}", error);
        }
        string value = text.Trim();
        if (!Updates.IsCanonicalVersion(value))
            throw new InvalidDataException($"invalid current version in {path}: expected major.minor.patch");
        return value;
    }

    public static void WriteCurrentVersion(string root, string version)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(root);
        if (!Updates.IsCanonicalVersion(version))
            throw new ArgumentException("version must be major.minor.patch", nameof(version));
        AtomicWriteAllText(CurrentVersionPath(root), version);
    }

    public static void AtomicWriteAllText(string path, string content)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(path);
        ArgumentNullException.ThrowIfNull(content);
        string fullPath = Path.GetFullPath(path);
        string? directory = Path.GetDirectoryName(fullPath);
        if (!string.IsNullOrEmpty(directory)) Directory.CreateDirectory(directory);
        string tempPath = fullPath + ".tmp-" + Guid.NewGuid().ToString("N");
        try
        {
            using (var stream = new FileStream(tempPath, FileMode.CreateNew, FileAccess.Write, FileShare.None))
            using (var writer = new StreamWriter(stream, new UTF8Encoding(false)))
            {
                writer.Write(content);
                writer.Flush();
                stream.Flush(flushToDisk: true);
            }
            if (OperatingSystem.IsWindows())
            {
                if (!MoveFileExW(tempPath, fullPath, MoveFileReplaceExisting | MoveFileWriteThrough))
                    throw new IOException(
                        $"MoveFileEx failed for {fullPath}: {new Win32Exception(Marshal.GetLastWin32Error()).Message}");
            }
            else
            {
                File.Move(tempPath, fullPath, overwrite: true);
            }
        }
        finally
        {
            try
            {
                if (File.Exists(tempPath)) File.Delete(tempPath);
            }
            catch (IOException)
            {
            }
            catch (UnauthorizedAccessException)
            {
            }
        }
    }

    private static string? OptionalVersion(JsonElement root, string name)
    {
        if (!root.TryGetProperty(name, out JsonElement element) || element.ValueKind == JsonValueKind.Null) return null;
        if (element.ValueKind != JsonValueKind.String || !Updates.IsCanonicalVersion(element.GetString()))
            throw new InvalidDataException($"Update state {name} must be major.minor.patch.");
        return element.GetString();
    }

    private static int OptionalAttempts(JsonElement root)
    {
        if (!root.TryGetProperty("attempts", out JsonElement element)) return 0;
        if (element.ValueKind != JsonValueKind.Number || !element.TryGetInt32(out int attempts) || attempts < 0)
            throw new InvalidDataException("Update state attempts must be a non-negative integer.");
        return attempts;
    }

    private static IReadOnlyList<string> ParseBad(JsonElement root)
    {
        if (!root.TryGetProperty("bad", out JsonElement element) || element.ValueKind == JsonValueKind.Null)
            return [];
        if (element.ValueKind != JsonValueKind.Array)
            throw new InvalidDataException("Update state bad must be an array.");
        var list = new List<string>();
        foreach (JsonElement item in element.EnumerateArray())
        {
            if (item.ValueKind != JsonValueKind.String || !Updates.IsCanonicalVersion(item.GetString()))
                throw new InvalidDataException("Update state bad entries must be major.minor.patch.");
            list.Add(item.GetString()!);
        }
        return list;
    }

    private static DateTimeOffset? OptionalTimestamp(JsonElement root, string name)
    {
        if (!root.TryGetProperty(name, out JsonElement element) || element.ValueKind == JsonValueKind.Null) return null;
        if (element.ValueKind != JsonValueKind.String)
            throw new InvalidDataException($"Update state {name} must be an RFC 3339 timestamp.");
        if (!DateTimeOffset.TryParse(element.GetString(), CultureInfo.InvariantCulture,
                DateTimeStyles.AssumeUniversal | DateTimeStyles.AdjustToUniversal, out DateTimeOffset parsed))
            throw new InvalidDataException($"Update state {name} must be an RFC 3339 timestamp.");
        return parsed;
    }

    private static string? OptionalString(JsonElement root, string name)
    {
        if (!root.TryGetProperty(name, out JsonElement element) || element.ValueKind == JsonValueKind.Null) return null;
        if (element.ValueKind != JsonValueKind.String)
            throw new InvalidDataException($"Update state {name} must be a string.");
        return element.GetString();
    }

    private static void WriteNullableString(Utf8JsonWriter writer, string name, string? value)
    {
        if (value is null) writer.WriteNull(name);
        else writer.WriteString(name, value);
    }

    [DllImport("kernel32.dll", EntryPoint = "MoveFileExW", CharSet = CharSet.Unicode, SetLastError = true,
        ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool MoveFileExW(string existingFileName, string newFileName, uint flags);
}
