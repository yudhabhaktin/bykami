using System.Text.Json;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Core.Protocol;

public class HeartbeatBuilderTests
{
    [Fact]
    public void MatchesThePlanPayloadFixture()
    {
        var actual = JsonSerializer.Serialize(CloudFixtures.Heartbeat(), CloudFixtures.Json);
        Assert.True(JsonNode.DeepEquals(JsonNode.Parse(actual), JsonNode.Parse(CloudFixtures.HeartbeatRequestJson)),
            actual);
    }

    [Fact]
    public void SendsInventoryOnlyWhenSuppliedAndKeepsExplicitNulls()
    {
        var inventory = JsonDocument.Parse("""[{"role":"camera","model":"Canon EOS 200D"}]""").RootElement.Clone();
        var request = HeartbeatBuilder.Build(
            CloudFixtures.BoothTime,
            10,
            new HeartbeatVersions("1.4.27", "1.4.27", "1.0.3", new Dictionary<string, string>(), "26100"),
            new HeartbeatApp("session", "ses_1", CloudFixtures.BoothTime, CloudFixtures.BoothTime),
            new HeartbeatUpdate("idle", "1.4.28", null),
            43,
            44,
            [new HeartbeatDevice(DeviceRole.Printer, "spooler", "DS-RX1", HealthState.Ok, null, LocalOverride: true)],
            new HeartbeatMedia(12, true),
            new HeartbeatQueues(2, 0, 1),
            64,
            "sha256:changed",
            inventory);
        Assert.Equal(44, request.Config.PendingVersion);
        Assert.Empty(request.Acks);
        var json = JsonSerializer.Serialize(request, CloudFixtures.Json);
        var body = JsonNode.Parse(json)!;
        Assert.Equal(64, body["disk_free_gb"]!.GetValue<long>());
        Assert.True(body["devices"]![0]!["local_override"]!.GetValue<bool>());
        Assert.Equal("ses_1", body["app"]!["session_id"]!.GetValue<string>());
        Assert.Equal("sha256:changed", body["inventory_hash"]!.GetValue<string>());
        Assert.Equal("camera", body["inventory"]![0]!["role"]!.GetValue<string>());
        Assert.True(body["media"]!["low"]!.GetValue<bool>());
        Assert.Equal(2, body["queues"]!["outbox"]!.GetValue<int>());
        Assert.Empty(body["acks"]!.AsArray());
    }

    [Fact]
    public void LocalOverrideIsOmittedWhenAbsent()
    {
        var json = JsonSerializer.Serialize(CloudFixtures.Heartbeat(), CloudFixtures.Json);
        Assert.DoesNotContain("local_override", json);
    }
}
