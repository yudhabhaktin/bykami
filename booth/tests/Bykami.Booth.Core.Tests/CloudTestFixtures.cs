using System.Text.Json;
using System.Text.Json.Serialization;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Core.Protocol;

public static class CloudFixtures
{
    public static readonly DateTimeOffset BoothTime = new(2027, 1, 10, 8, 0, 0, TimeSpan.Zero);

    public static readonly JsonSerializerOptions Json = new()
    {
        Converters =
        {
            new Rfc3339DateTimeOffsetConverter(),
            new JsonStringEnumConverter(JsonNamingPolicy.SnakeCaseLower, allowIntegerValues: false)
        }
    };

    public const string HeartbeatRequestJson = """
        {
          "booth_time": "2027-01-10T08:00:00Z",
          "uptime_s": 86400,
          "versions": {
            "app": "1.4.27",
            "supervisor": "1.4.27",
            "launcher": "1.0.3",
            "vendor": {"canon-edsdk": "13.21.10"},
            "windows": "10.0.26100.xxxx"
          },
          "app": {
            "state": "idle",
            "session_id": null,
            "live_since": null,
            "last_status_at": "2027-01-10T08:00:00Z"
          },
          "update": {"state": "idle", "target": null, "error": null},
          "config": {"applied_version": 42, "pending_version": null},
          "devices": [
            {"role": "camera", "driver": "canon-edsdk", "model": "Canon EOS 200D", "health": "ok", "code": null},
            {"role": "printer", "driver": "spooler", "model": "DS-RX1", "health": "degraded", "code": "paper_low"}
          ],
          "media": {"sheets_remaining": 312, "low": false},
          "queues": {"outbox": 0, "uploads": 3, "print": 0},
          "disk_free_gb": 120,
          "inventory_hash": "sha256:deadbeef",
          "inventory": null,
          "acks": [{"id": "cmd_1", "status": "done", "detail": ""}]
        }
        """;

    public const string EnrollResponseJson = """
        {
          "server_time": "2026-12-19T04:00:00.123456789Z",
          "booth_id": "bth_01",
          "outlet": {
            "id": "out_1",
            "code": "jajag",
            "timezone": "Asia/Jakarta",
            "name": "Jajag #1",
            "address": "Jl. Jajag",
            "latitude": -7.8,
            "longitude": 110.4,
            "active": true
          },
          "token": "tok_enrolled"
        }
        """;

    public const string HeartbeatResponseJson = """
        {
          "server_time": "2027-01-10T08:00:05.987654321Z",
          "heartbeat_interval_s": 30,
          "min_version": "1.3.0",
          "booth": {
            "id": "bth_01",
            "name": "Jajag #1",
            "placement": "lantai 1",
            "outlet": {
              "id": "out_1",
              "code": "jajag",
              "timezone": "Asia/Jakarta",
              "name": "Jajag #1",
              "address": "Jl. Jajag",
              "latitude": -7.8,
              "longitude": 110.4,
              "active": true
            }
          },
          "config_version": 43,
          "release": {
            "version": "1.4.28",
            "manifest_b64": "e30=",
            "signature_b64": "c2ln",
            "urls": ["https://github.com/yudhabhaktin/bykami/releases/download/booth-v1.4.28/bykami-booth-1.4.28-win-x64.zip"],
            "urgent": false
          },
          "vendor": [{"name": "canon-edsdk", "version": "13.21.10", "sha256": "abc"}],
          "commands": [
            {"id": "cmd_1", "kind": "restart_app", "args": {"force": true}, "expires_at": "2027-01-10T09:00:00Z"}
          ]
        }
        """;

    public static HeartbeatRequest Heartbeat() => HeartbeatBuilder.Build(
        BoothTime,
        86400,
        new HeartbeatVersions("1.4.27", "1.4.27", "1.0.3", new Dictionary<string, string> { ["canon-edsdk"] = "13.21.10" }, "10.0.26100.xxxx"),
        new HeartbeatApp("idle", null, null, BoothTime),
        new HeartbeatUpdate("idle", null, null),
        42,
        null,
        [
            new HeartbeatDevice(DeviceRole.Camera, "canon-edsdk", "Canon EOS 200D", HealthState.Ok, null),
            new HeartbeatDevice(DeviceRole.Printer, "spooler", "DS-RX1", HealthState.Degraded, "paper_low")
        ],
        new HeartbeatMedia(312, false),
        new HeartbeatQueues(0, 3, 0),
        120,
        "sha256:deadbeef",
        null,
        [new HeartbeatAck("cmd_1", AckStatus.Done, "")]);
}
