using System.Text.Json;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Core.Protocol;
using Xunit;

public class BoothStatusTests
{
    private static readonly DateTimeOffset Time = new(2027, 1, 10, 8, 0, 0, TimeSpan.Zero);
    private static readonly StatusDeviceInfo[] Devices =
    [
        new(DeviceRole.Camera, "canon-edsdk", "Canon EOS 200D", HealthState.Ok),
        new(DeviceRole.Printer, "spooler", "DS-RX1", HealthState.Degraded, "paper_low", true)
    ];

    [Fact]
    public void StateMappingPrecedence()
    {
        Assert.Equal(BoothState.Printing, BoothStatusBuilder.MapState(true, true, true, true));
        Assert.Equal(BoothState.Session, BoothStatusBuilder.MapState(false, true, true, true));
        Assert.Equal(BoothState.Closed, BoothStatusBuilder.MapState(false, false, true, true));
        Assert.Equal(BoothState.Maintenance, BoothStatusBuilder.MapState(false, false, false, true));
        Assert.Equal(BoothState.Idle, BoothStatusBuilder.MapState(false, false, false, false));
    }

    [Fact]
    public void ComposerMapsSnapshotFieldsAndMediaThreshold()
    {
        var composer = new BoothStatusComposer();
        var status = composer.Compose(new StatusSnapshot(
            true, true, false, false, "ses_1", Time, Devices, 51, 2, 3, 4, 43, null));
        Assert.Equal(BoothState.Printing, status.State);
        Assert.Equal("ses_1", status.SessionId);
        Assert.Equal(Time, status.LiveSince);
        Assert.Equal(2, status.Devices.Count);
        Assert.Equal(DeviceRole.Camera, status.Devices[0].Role);
        Assert.Equal("canon-edsdk", status.Devices[0].Driver);
        Assert.Equal("Canon EOS 200D", status.Devices[0].Model);
        Assert.Equal(HealthState.Ok, status.Devices[0].Health);
        Assert.Null(status.Devices[0].LocalOverride);
        Assert.Equal(DeviceRole.Printer, status.Devices[1].Role);
        Assert.Equal("paper_low", status.Devices[1].Code);
        Assert.True(status.Devices[1].LocalOverride);
        Assert.Equal(51, status.Media.SheetsRemaining);
        Assert.False(status.Media.Low);
        Assert.Equal(2, status.Outbox.Outbox);
        Assert.Equal(3, status.Outbox.Uploads);
        Assert.Equal(4, status.Outbox.Print);
        Assert.Equal(43, status.ConfigVersion);
        Assert.Null(status.InventoryHash);
        Assert.Null(status.Inventory);

        var low = composer.Compose(new StatusSnapshot(
            false, false, false, false, null, null, [], 50, 0, 0, 0, 0, null));
        Assert.Equal(BoothState.Idle, low.State);
        Assert.True(low.Media.Low);
        Assert.Null(low.SessionId);
        Assert.Null(low.LiveSince);
        Assert.Equal(50, low.Media.SheetsRemaining);

        var closed = composer.Compose(new StatusSnapshot(false, false, true, true, null, null, [], 1, 0, 0, 0, 1, null));
        Assert.Equal(BoothState.Closed, closed.State);
        var maintenance = composer.Compose(new StatusSnapshot(false, false, false, true, null, null, [], 1, 0, 0, 0, 1, null));
        Assert.Equal(BoothState.Maintenance, maintenance.State);
    }

    [Fact]
    public void InventoryHashAndChangeDetection()
    {
        string json = BoothInventory.Serialize(
        [
            new InventoryItem(DeviceRole.Camera, "sim-camera", "Sim Camera"),
            new InventoryItem(DeviceRole.Printer, "spooler", "DS-RX1", "DS-RX1", "USB001")
        ]);
        Assert.Contains("\"role\":\"camera\"", json);
        Assert.Contains("\"queue\":\"DS-RX1\"", json);
        string hash = BoothInventory.Hash(json);
        Assert.StartsWith("sha256:", hash);
        Assert.Equal(7 + 64, hash.Length);
        Assert.Equal(hash, BoothInventory.Hash(json));
        Assert.NotEqual(hash, BoothInventory.Hash(json + " "));

        var composer = new BoothStatusComposer();
        var snapshot = new StatusSnapshot(false, false, false, false, null, null, [], 100, 0, 0, 0, 7, json);
        var first = composer.Compose(snapshot);
        Assert.Equal(hash, first.InventoryHash);
        Assert.NotNull(first.Inventory);
        Assert.Equal(JsonValueKind.Array, first.Inventory!.Value.ValueKind);
        Assert.Equal(2, first.Inventory.Value.GetArrayLength());

        var second = composer.Compose(snapshot);
        Assert.Equal(hash, second.InventoryHash);
        Assert.Null(second.Inventory);

        composer.ResetInventory();
        var afterReconnect = composer.Compose(snapshot);
        Assert.Equal(hash, afterReconnect.InventoryHash);
        Assert.NotNull(afterReconnect.Inventory);

        string changed = json.Replace("sim-camera", "canon-edsdk");
        var third = composer.Compose(snapshot with { InventoryJson = changed });
        Assert.NotNull(third.InventoryHash);
        Assert.NotEqual(hash, third.InventoryHash);
        Assert.NotNull(third.Inventory);

        var roundTrip = Assert.IsType<StatusMessage>(PipeMessageCodec.Parse(PipeMessageCodec.Serialize(afterReconnect)));
        Assert.Equal(afterReconnect.InventoryHash, roundTrip.InventoryHash);
        Assert.NotNull(roundTrip.Inventory);
        Assert.Equal(afterReconnect.Inventory!.Value.GetRawText(), roundTrip.Inventory!.Value.GetRawText());
        Assert.Equal(BoothState.Idle, roundTrip.State);
    }

    [Fact]
    public void InvalidOrAbsentInventoryIsOmitted()
    {
        var composer = new BoothStatusComposer();
        var missing = composer.Compose(new StatusSnapshot(false, false, false, false, null, null, [], 10, 0, 0, 0, 0, null));
        Assert.Null(missing.InventoryHash);
        Assert.Null(missing.Inventory);
        var invalid = composer.Compose(new StatusSnapshot(false, false, false, false, null, null, [], 10, 0, 0, 0, 0, "not json"));
        Assert.Null(invalid.InventoryHash);
        Assert.Null(invalid.Inventory);
        var scalar = composer.Compose(new StatusSnapshot(false, false, false, false, null, null, [], 10, 0, 0, 0, 0, "42"));
        Assert.Null(scalar.InventoryHash);
        Assert.Null(scalar.Inventory);
    }
}

public class StoreStatusCountsTests : Fixture
{
    [Fact]
    public void CountsOutboxUploadsAndPrintJobs()
    {
        string session = Db.Start("sim", Catalog.Embedded().Only, new SimPayment(Time));
        Db.MarkPaid(session);
        Db.LoadRoll();
        Db.Execute("""
            INSERT INTO outbox(id,kind,payload,created_at) VALUES
            ('o1','upload','{}',1),('o2','event','{}',1),('o3','upload','{}',1)
            """);
        Db.Execute("UPDATE outbox SET sent_at=1 WHERE id='o3'");
        Db.Submit(session, new Bykami.Booth.Core.Devices.PrintRequest("sheet.jpg", Bykami.Booth.Core.Devices.Layout.FourR, 1, false));

        Assert.Equal(1, Db.PendingOutbox);
        Assert.Equal(1, Db.PendingUploads);
        Assert.Equal(1, Db.PendingPrintJobs);
        Assert.Equal("ok", Db.IntegrityCheck());
        var counts = Db.DiagnosticsCounts();
        Assert.Equal(1, counts["sessions"]);
        Assert.Equal(3, counts["outbox"]);
        Assert.Equal(1, counts["print_jobs"]);
        Assert.Equal(0, counts["config_snapshots"]);
    }
}
