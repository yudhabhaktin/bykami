using System.Text.Json;
using System.Text.Json.Serialization;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Core.Protocol;

public enum BoothState { Idle, Session, Printing, Maintenance, Closed }

public enum AckStatus { Done, Failed, Rejected }

public enum ExitReason { Update, Restart }

[JsonPolymorphic(TypeDiscriminatorPropertyName = "t")]
[JsonDerivedType(typeof(HelloMessage), "hello")]
[JsonDerivedType(typeof(StatusMessage), "status")]
[JsonDerivedType(typeof(AckMessage), "ack")]
[JsonDerivedType(typeof(EnrollMessage), "enroll")]
[JsonDerivedType(typeof(CommandMessage), "command")]
[JsonDerivedType(typeof(ConfigAvailableMessage), "config_available")]
[JsonDerivedType(typeof(UpdateStatusMessage), "update_status")]
[JsonDerivedType(typeof(ExitMessage), "exit")]
[JsonDerivedType(typeof(EnrollResultMessage), "enroll_result")]
public abstract record PipeMessage;

public sealed record HelloMessage : PipeMessage
{
    [JsonPropertyName("version")] public required string Version { get; init; }
    [JsonPropertyName("pid")] public required int Pid { get; init; }
}

public sealed record StatusMessage : PipeMessage
{
    [JsonPropertyName("state")] public required BoothState State { get; init; }
    [JsonPropertyName("session_id")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public string? SessionId { get; init; }
    [JsonPropertyName("live_since")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public DateTimeOffset? LiveSince { get; init; }
    [JsonPropertyName("devices")] public required IReadOnlyList<StatusDevice> Devices { get; init; }
    [JsonPropertyName("media")] public required StatusMedia Media { get; init; }
    [JsonPropertyName("outbox")] public required StatusOutbox Outbox { get; init; }
    [JsonPropertyName("config_version")] public required int ConfigVersion { get; init; }
    // Stage 6a-2 addition: discovery inventory forwarded to the heartbeat when its hash changes.
    [JsonPropertyName("inventory_hash")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public string? InventoryHash { get; init; }
    [JsonPropertyName("inventory")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public JsonElement? Inventory { get; init; }
}

public sealed record StatusDevice
{
    [JsonPropertyName("role")] public required DeviceRole Role { get; init; }
    [JsonPropertyName("driver")] public required string Driver { get; init; }
    [JsonPropertyName("model")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public string? Model { get; init; }
    [JsonPropertyName("health")] public required HealthState Health { get; init; }
    [JsonPropertyName("code")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public string? Code { get; init; }
    [JsonPropertyName("local_override")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public bool? LocalOverride { get; init; }
}

public sealed record StatusMedia
{
    [JsonPropertyName("sheets_remaining")] public required int SheetsRemaining { get; init; }
    [JsonPropertyName("low")] public required bool Low { get; init; }
}

// Nested counters mirror the heartbeat "queues" object.
public sealed record StatusOutbox
{
    [JsonPropertyName("outbox")] public required int Outbox { get; init; }
    [JsonPropertyName("uploads")] public required int Uploads { get; init; }
    [JsonPropertyName("print")] public required int Print { get; init; }
}

public sealed record AckMessage : PipeMessage
{
    [JsonPropertyName("id")] public required string Id { get; init; }
    [JsonPropertyName("status")] public required AckStatus Status { get; init; }
    [JsonPropertyName("detail")] public required string Detail { get; init; }
}

public sealed record EnrollMessage : PipeMessage
{
    [JsonPropertyName("code")] public required string Code { get; init; }
}

public sealed record CommandMessage : PipeMessage
{
    [JsonPropertyName("id")] public required string Id { get; init; }
    [JsonPropertyName("kind")] public required string Kind { get; init; }
    [JsonPropertyName("args")] public required JsonElement Args { get; init; }
}

public sealed record ConfigAvailableMessage : PipeMessage
{
    [JsonPropertyName("version")] public required int Version { get; init; }
}

public sealed record UpdateStatusMessage : PipeMessage
{
    [JsonPropertyName("state")] public required string State { get; init; }
    [JsonPropertyName("target")] public required string? Target { get; init; }
}

public sealed record ExitMessage : PipeMessage
{
    [JsonPropertyName("reason")] public required ExitReason Reason { get; init; }
}

// Addition to plan §3.3: the Supervisor's reply to an App "enroll" message.
public sealed record EnrollResultMessage : PipeMessage
{
    [JsonPropertyName("ok")] public required bool Ok { get; init; }
    [JsonPropertyName("booth_id")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public string? BoothId { get; init; }
    [JsonPropertyName("outlet")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public BoothOutlet? Outlet { get; init; }
    [JsonPropertyName("error")]
    [JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    public string? Error { get; init; }
}
