using System.Text.Json;
using System.Text.Json.Serialization;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Core.Protocol;

namespace Bykami.Booth.Core.Cloud;

public enum BoothComponent { Supervisor, App }

public sealed record MachineInfo(
    [property: JsonPropertyName("name")] string Name,
    [property: JsonPropertyName("windows_build")] string WindowsBuild,
    [property: JsonPropertyName("fingerprint")] string Fingerprint);

public sealed record BoothEnrollRequest(
    [property: JsonPropertyName("code")] string Code,
    [property: JsonPropertyName("machine")] MachineInfo Machine);

public sealed record BoothOutlet(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("code")] string Code,
    [property: JsonPropertyName("timezone")] string Timezone,
    [property: JsonPropertyName("name")] string Name,
    [property: JsonPropertyName("address")] string Address,
    [property: JsonPropertyName("latitude")] double Latitude,
    [property: JsonPropertyName("longitude")] double Longitude,
    [property: JsonPropertyName("active")] bool Active);

public sealed record BoothInfo(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("name")] string Name,
    [property: JsonPropertyName("placement")] string Placement,
    [property: JsonPropertyName("outlet")] BoothOutlet Outlet);

public sealed record BoothEnrollment(
    [property: JsonPropertyName("server_time")] DateTimeOffset? ServerTime,
    [property: JsonPropertyName("booth_id")] string BoothId,
    [property: JsonPropertyName("outlet")] BoothOutlet Outlet,
    [property: JsonPropertyName("token")] string Token);

public sealed record BoothConfigResponse(
    bool NotModified,
    string? ETag,
    int? Version,
    string? RawJson,
    DateTimeOffset? ServerTime);

public sealed record BoothEvent(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("kind")] string Kind,
    [property: JsonPropertyName("at")] DateTimeOffset At,
    [property: JsonPropertyName("data")] IReadOnlyDictionary<string, object> Data,
    [property: JsonPropertyName("session_id")]
    [property: JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    string? SessionId = null);

public sealed record BoothEventsRequest(
    [property: JsonPropertyName("events")] IReadOnlyList<BoothEvent> Events);

public sealed record BoothEventsResponse(
    [property: JsonPropertyName("accepted")] string[] Accepted,
    [property: JsonPropertyName("duplicates")] string[] Duplicates,
    [property: JsonPropertyName("server_time")] DateTimeOffset? ServerTime);

public sealed record BoothDiagnosticsResponse(
    [property: JsonPropertyName("command_id")] string CommandId,
    [property: JsonPropertyName("server_time")] DateTimeOffset? ServerTime);

public sealed record TemplateDesign(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("name")] string Name,
    [property: JsonPropertyName("layout")] string Layout,
    [property: JsonPropertyName("cells")] Cell[] Cells,
    [property: JsonPropertyName("sha256")] string Sha256,
    [property: JsonIgnore] byte[]? Png = null);

public sealed record BoothReportRequest(
    [property: JsonPropertyName("outlet")] string Outlet,
    [property: JsonPropertyName("templates")] IReadOnlyList<TemplateDesign> Templates);

public sealed record BoothReportResponse(
    [property: JsonPropertyName("want")] string[]? Want);

public sealed record HeartbeatVersions(
    [property: JsonPropertyName("app")] string App,
    [property: JsonPropertyName("supervisor")] string Supervisor,
    [property: JsonPropertyName("launcher")] string Launcher,
    [property: JsonPropertyName("vendor")] IReadOnlyDictionary<string, string> Vendor,
    [property: JsonPropertyName("windows")] string Windows);

public sealed record HeartbeatApp(
    [property: JsonPropertyName("state")] string State,
    [property: JsonPropertyName("session_id")] string? SessionId,
    [property: JsonPropertyName("live_since")] DateTimeOffset? LiveSince,
    [property: JsonPropertyName("last_status_at")] DateTimeOffset? LastStatusAt);

public sealed record HeartbeatUpdate(
    [property: JsonPropertyName("state")] string State,
    [property: JsonPropertyName("target")] string? Target,
    [property: JsonPropertyName("error")] string? Error);

public sealed record HeartbeatConfig(
    [property: JsonPropertyName("applied_version")] int AppliedVersion,
    [property: JsonPropertyName("pending_version")] int? PendingVersion);

public sealed record HeartbeatDevice(
    [property: JsonPropertyName("role")] DeviceRole Role,
    [property: JsonPropertyName("driver")] string Driver,
    [property: JsonPropertyName("model")] string Model,
    [property: JsonPropertyName("health")] HealthState Health,
    [property: JsonPropertyName("code")] string? Code,
    [property: JsonPropertyName("local_override")]
    [property: JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)]
    bool? LocalOverride = null);

public sealed record HeartbeatMedia(
    [property: JsonPropertyName("sheets_remaining")] int SheetsRemaining,
    [property: JsonPropertyName("low")] bool Low);

public sealed record HeartbeatQueues(
    [property: JsonPropertyName("outbox")] int Outbox,
    [property: JsonPropertyName("uploads")] int Uploads,
    [property: JsonPropertyName("print")] int Print);

public sealed record HeartbeatAck(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("status")] AckStatus Status,
    [property: JsonPropertyName("detail")] string Detail);

public sealed record HeartbeatRequest(
    [property: JsonPropertyName("booth_time")] DateTimeOffset BoothTime,
    [property: JsonPropertyName("uptime_s")] long UptimeS,
    [property: JsonPropertyName("versions")] HeartbeatVersions Versions,
    [property: JsonPropertyName("app")] HeartbeatApp App,
    [property: JsonPropertyName("update")] HeartbeatUpdate Update,
    [property: JsonPropertyName("config")] HeartbeatConfig Config,
    [property: JsonPropertyName("devices")] IReadOnlyList<HeartbeatDevice> Devices,
    [property: JsonPropertyName("media")] HeartbeatMedia Media,
    [property: JsonPropertyName("queues")] HeartbeatQueues Queues,
    [property: JsonPropertyName("disk_free_gb")] long DiskFreeGb,
    [property: JsonPropertyName("inventory_hash")] string? InventoryHash,
    [property: JsonPropertyName("inventory")] JsonElement? Inventory,
    [property: JsonPropertyName("acks")] IReadOnlyList<HeartbeatAck> Acks);

public sealed record BoothRelease(
    [property: JsonPropertyName("version")] string Version,
    [property: JsonPropertyName("manifest_b64")] string ManifestB64,
    [property: JsonPropertyName("signature_b64")] string SignatureB64,
    [property: JsonPropertyName("urls")] string[] Urls,
    [property: JsonPropertyName("urgent")] bool Urgent);

public sealed record BoothVendor(
    [property: JsonPropertyName("name")] string Name,
    [property: JsonPropertyName("version")] string Version,
    [property: JsonPropertyName("sha256")] string Sha256);

public sealed record BoothCommand(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("kind")] string Kind,
    [property: JsonPropertyName("args")] JsonElement Args,
    [property: JsonPropertyName("expires_at")] DateTimeOffset ExpiresAt);

public sealed record HeartbeatResponse(
    [property: JsonPropertyName("server_time")] DateTimeOffset? ServerTime,
    [property: JsonPropertyName("heartbeat_interval_s")] int? HeartbeatIntervalS,
    [property: JsonPropertyName("min_version")] string MinVersion,
    [property: JsonPropertyName("booth")] BoothInfo Booth,
    [property: JsonPropertyName("config_version")] int ConfigVersion,
    [property: JsonPropertyName("release")] BoothRelease? Release,
    [property: JsonPropertyName("vendor")] BoothVendor[] Vendor,
    [property: JsonPropertyName("commands")] BoothCommand[] Commands);

public sealed record BoothErrorEnvelope(
    [property: JsonPropertyName("error")] string? Error,
    [property: JsonPropertyName("code")] string? Code);

public sealed record BoothGalleryRequest(
    [property: JsonPropertyName("session_id")] string SessionId);

public sealed record BoothGallery(
    [property: JsonPropertyName("gallery_id")] string GalleryId,
    [property: JsonPropertyName("token")] string Token,
    [property: JsonPropertyName("url")] string Url,
    [property: JsonPropertyName("expires_at")] DateTimeOffset ExpiresAt)
{
    // The token and URL are capabilities; never let a record's default
    // ToString put them into a log line or an exception.
    public override string ToString() => $"BoothGallery {{ GalleryId = {GalleryId}, ExpiresAt = {ExpiresAt} }}";
}

public sealed record BoothUploadRequest(
    [property: JsonPropertyName("session_id")] string SessionId,
    [property: JsonPropertyName("photo_id")] string PhotoId,
    [property: JsonPropertyName("kind")] string Kind,
    [property: JsonPropertyName("sha256")] string Sha256,
    [property: JsonPropertyName("bytes")] long Bytes,
    [property: JsonPropertyName("content_type")] string ContentType);

public sealed record BoothUploadCreated(
    [property: JsonPropertyName("upload_id")] string UploadId,
    [property: JsonPropertyName("put_url")] string PutUrl,
    [property: JsonPropertyName("expires_in")] int? ExpiresIn)
{
    public override string ToString() => $"BoothUploadCreated {{ UploadId = {UploadId}, ExpiresIn = {ExpiresIn} }}";
}

public sealed record BoothUploadComplete(
    [property: JsonPropertyName("upload_id")] string UploadId,
    [property: JsonPropertyName("state")] string State);

public sealed record BoothDeliveryRequest(
    [property: JsonPropertyName("session_id")] string SessionId,
    [property: JsonPropertyName("phone")] string Phone,
    [property: JsonPropertyName("consent_version")] string ConsentVersion)
{
    public override string ToString()
        => $"BoothDeliveryRequest {{ SessionId = {SessionId}, ConsentVersion = {ConsentVersion} }}";
}

public sealed record BoothDelivery(
    [property: JsonPropertyName("delivery_id")] string DeliveryId,
    [property: JsonPropertyName("gallery_id")] string GalleryId,
    [property: JsonPropertyName("state")] string State);
