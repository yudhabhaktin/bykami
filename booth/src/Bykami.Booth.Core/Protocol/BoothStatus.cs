using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Core.Protocol;

public sealed record StatusDeviceInfo(
    DeviceRole Role,
    string Driver,
    string? Model,
    HealthState Health,
    string? Code = null,
    bool? LocalOverride = null);

/// <summary>Pure input for one App status message.</summary>
public sealed record StatusSnapshot(
    bool Printing,
    bool SessionLive,
    bool Closed,
    bool Maintenance,
    string? SessionId,
    DateTimeOffset? LiveSince,
    IReadOnlyList<StatusDeviceInfo> Devices,
    int SheetsRemaining,
    int Outbox,
    int Uploads,
    int Print,
    int ConfigVersion,
    string? InventoryJson);

public static class BoothStatusBuilder
{
    /// <summary>
    /// State precedence: an active print job, then a live session, then the
    /// closed screen (local temporary close or cloud hours), then maintenance
    /// (settings, recovery, unconfigured, device fault), else idle.
    /// </summary>
    public static BoothState MapState(bool printing, bool sessionLive, bool closed, bool maintenance)
    {
        if (printing) return BoothState.Printing;
        if (sessionLive) return BoothState.Session;
        if (closed) return BoothState.Closed;
        if (maintenance) return BoothState.Maintenance;
        return BoothState.Idle;
    }
}

public sealed record InventoryItem(DeviceRole Role, string Driver, string? Model = null, string? Queue = null, string? Port = null);

public static class BoothInventory
{
    private static readonly JsonSerializerOptions Json = new()
    {
        PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower,
        DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull,
        Converters = { new JsonStringEnumConverter(JsonNamingPolicy.SnakeCaseLower, allowIntegerValues: false) }
    };

    public static string Serialize(IEnumerable<InventoryItem> items)
    {
        ArgumentNullException.ThrowIfNull(items);
        return JsonSerializer.Serialize(items.ToArray(), Json);
    }

    public static string Hash(string json)
    {
        ArgumentNullException.ThrowIfNull(json);
        return "sha256:" + Convert.ToHexStringLower(SHA256.HashData(Encoding.UTF8.GetBytes(json)));
    }
}

/// <summary>
/// Builds status messages on the App's UI dispatcher and remembers which
/// inventory hash was already sent so the full list only travels on change.
/// Reset on reconnect so a restarted Supervisor receives the list again.
/// </summary>
public sealed class BoothStatusComposer
{
    private string? lastInventoryHash;

    public StatusMessage Compose(StatusSnapshot snapshot)
    {
        ArgumentNullException.ThrowIfNull(snapshot);
        int sheets = Math.Max(0, snapshot.SheetsRemaining);
        int configVersion = Math.Max(0, snapshot.ConfigVersion);
        string? hash = null;
        JsonElement? inventory = null;
        if (!string.IsNullOrWhiteSpace(snapshot.InventoryJson) && TryCloneInventory(snapshot.InventoryJson, out var element))
        {
            hash = BoothInventory.Hash(snapshot.InventoryJson);
            if (!string.Equals(hash, lastInventoryHash, StringComparison.Ordinal))
            {
                inventory = element;
                lastInventoryHash = hash;
            }
        }
        else
        {
            lastInventoryHash = null;
        }

        return new StatusMessage
        {
            State = BoothStatusBuilder.MapState(snapshot.Printing, snapshot.SessionLive,
                snapshot.Closed, snapshot.Maintenance),
            SessionId = string.IsNullOrWhiteSpace(snapshot.SessionId) ? null : snapshot.SessionId,
            LiveSince = snapshot.LiveSince,
            Devices = snapshot.Devices.Select(device => new StatusDevice
            {
                Role = device.Role,
                Driver = string.IsNullOrWhiteSpace(device.Driver) ? "none" : device.Driver,
                Model = string.IsNullOrWhiteSpace(device.Model) ? null : device.Model,
                Health = device.Health,
                Code = string.IsNullOrWhiteSpace(device.Code) ? null : device.Code,
                LocalOverride = device.LocalOverride
            }).ToArray(),
            Media = new StatusMedia { SheetsRemaining = sheets, Low = sheets <= Store.LowMedia },
            Outbox = new StatusOutbox
            {
                Outbox = Math.Max(0, snapshot.Outbox),
                Uploads = Math.Max(0, snapshot.Uploads),
                Print = Math.Max(0, snapshot.Print)
            },
            ConfigVersion = configVersion,
            InventoryHash = hash,
            Inventory = inventory
        };
    }

    public void ResetInventory() => lastInventoryHash = null;

    private static bool TryCloneInventory(string json, out JsonElement element)
    {
        element = default;
        try
        {
            using var document = JsonDocument.Parse(json);
            if (document.RootElement.ValueKind is not (JsonValueKind.Array or JsonValueKind.Object)) return false;
            element = document.RootElement.Clone();
            return true;
        }
        catch (JsonException)
        {
            return false;
        }
    }
}
