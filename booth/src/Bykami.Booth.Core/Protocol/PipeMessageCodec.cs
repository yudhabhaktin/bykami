using System.Diagnostics.CodeAnalysis;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace Bykami.Booth.Core.Protocol;

public static class PipeMessageCodec
{
    private static readonly JsonSerializerOptions Json = new()
    {
        Converters =
        {
            new Rfc3339DateTimeOffsetConverter(),
            new JsonStringEnumConverter(JsonNamingPolicy.SnakeCaseLower, allowIntegerValues: false)
        }
    };

    public static string Serialize(PipeMessage message)
    {
        ArgumentNullException.ThrowIfNull(message);
        return JsonSerializer.Serialize(message, Json);
    }

    public static string SerializeLine(PipeMessage message) => Serialize(message) + "\n";

    public static PipeMessage? Parse(string? line) => TryParse(line, out var message) ? message : null;

    public static bool TryParse(string? line, [NotNullWhen(true)] out PipeMessage? message)
    {
        message = null;
        if (string.IsNullOrWhiteSpace(line)) return false;
        var trimmed = line.Trim();
        if (trimmed.AsSpan().IndexOfAny('\r', '\n') >= 0) return false;
        try
        {
            var parsed = JsonSerializer.Deserialize<PipeMessage>(trimmed, Json);
            if (parsed is null || !IsValid(parsed)) return false;
            message = parsed;
            return true;
        }
        catch (JsonException)
        {
            return false;
        }
        catch (NotSupportedException)
        {
            return false;
        }
    }

    private static bool IsValid(PipeMessage message) => message switch
    {
        HelloMessage m => !string.IsNullOrWhiteSpace(m.Version) && m.Pid > 0,
        StatusMessage m => m.Devices is not null && m.Media is not null && m.Outbox is not null &&
            m.ConfigVersion >= 0 && (m.InventoryHash is null || !string.IsNullOrWhiteSpace(m.InventoryHash)) &&
            (m.Inventory is null || m.Inventory.Value.ValueKind is JsonValueKind.Array or JsonValueKind.Object) &&
            m.Devices.All(d => d is not null && !string.IsNullOrWhiteSpace(d.Driver)),
        AckMessage m => !string.IsNullOrWhiteSpace(m.Id) && m.Detail is not null,
        EnrollMessage m => !string.IsNullOrWhiteSpace(m.Code),
        CommandMessage m => !string.IsNullOrWhiteSpace(m.Id) && !string.IsNullOrWhiteSpace(m.Kind) &&
            m.Args.ValueKind == JsonValueKind.Object,
        ConfigAvailableMessage m => m.Version >= 0,
        UpdateStatusMessage m => !string.IsNullOrWhiteSpace(m.State) &&
            (m.Target is null || !string.IsNullOrWhiteSpace(m.Target)),
        ExitMessage => true,
        EnrollResultMessage m => m.Ok ? !string.IsNullOrWhiteSpace(m.BoothId) : !string.IsNullOrWhiteSpace(m.Error),
        _ => false
    };
}
