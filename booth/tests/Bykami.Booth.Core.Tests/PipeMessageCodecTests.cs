using System.Text.Json;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Core.Protocol;

public class PipeMessageCodecTests
{
    private static readonly BoothOutlet Outlet = new("out_1", "jajag", "Asia/Jakarta", "Jajag #1", "Jl. Jajag", -7.8, 110.4, true);
    private static readonly DateTimeOffset Time = new(2027, 1, 10, 8, 0, 0, TimeSpan.Zero);

    private static PipeMessage[] Messages() =>
    [
        new HelloMessage { Version = "1.4.27", Pid = 4242 },
        new StatusMessage
        {
            State = BoothState.Session,
            SessionId = "ses_1",
            LiveSince = Time,
            Devices =
            [
                new StatusDevice { Role = DeviceRole.Camera, Driver = "canon-edsdk", Model = "Canon EOS 200D", Health = HealthState.Ok },
                new StatusDevice { Role = DeviceRole.Printer, Driver = "spooler", Health = HealthState.Degraded, Code = "paper_low", LocalOverride = true }
            ],
            Media = new StatusMedia { SheetsRemaining = 312, Low = false },
            Outbox = new StatusOutbox { Outbox = 0, Uploads = 3, Print = 0 },
            ConfigVersion = 43
        },
        new StatusMessage
        {
            State = BoothState.Idle,
            Devices = [],
            Media = new StatusMedia { SheetsRemaining = 0, Low = true },
            Outbox = new StatusOutbox { Outbox = 0, Uploads = 0, Print = 0 },
            ConfigVersion = 0
        },
        new AckMessage { Id = "cmd_1", Status = AckStatus.Done, Detail = "" },
        new AckMessage { Id = "cmd_2", Status = AckStatus.Failed, Detail = "printer offline" },
        new AckMessage { Id = "cmd_3", Status = AckStatus.Rejected, Detail = "busy" },
        new EnrollMessage { Code = "ABCDEFGH" },
        new CommandMessage { Id = "cmd_4", Kind = "reload_config", Args = JsonDocument.Parse("{}").RootElement.Clone() },
        new CommandMessage { Id = "cmd_5", Kind = "clear_cache", Args = JsonDocument.Parse("""{"force":true}""").RootElement.Clone() },
        new ConfigAvailableMessage { Version = 43 },
        new UpdateStatusMessage { State = "downloading", Target = "1.4.28" },
        new UpdateStatusMessage { State = "idle", Target = null },
        new ExitMessage { Reason = ExitReason.Update },
        new ExitMessage { Reason = ExitReason.Restart },
        new EnrollResultMessage { Ok = true, BoothId = "bth_01", Outlet = Outlet },
        new EnrollResultMessage { Ok = false, Error = "code expired or used" }
    ];

    [Fact]
    public void RoundTripsEveryMessage()
    {
        Assert.Equal(16, Messages().Length);
        foreach (var message in Messages())
        {
            var line = PipeMessageCodec.Serialize(message);
            Assert.DoesNotContain('\n', line);
            Assert.DoesNotContain('\r', line);
            var parsed = PipeMessageCodec.Parse(line);
            Assert.NotNull(parsed);
            Assert.Equal(message.GetType(), parsed.GetType());
            Assert.Equal(line, PipeMessageCodec.Serialize(parsed));
            Assert.Equal(line + "\n", PipeMessageCodec.SerializeLine(message));
            Assert.Equal(message.GetType(), PipeMessageCodec.Parse(line + "\n")!.GetType());
        }
    }

    [Fact]
    public void UsesThePlanDiscriminatorsAndFieldNames()
    {
        var hello = JsonNode.Parse(PipeMessageCodec.Serialize(new HelloMessage { Version = "1.4.27", Pid = 1234 }))!;
        Assert.Equal("hello", hello["t"]!.GetValue<string>());
        Assert.Equal("1.4.27", hello["version"]!.GetValue<string>());
        Assert.Equal(1234, hello["pid"]!.GetValue<int>());

        var status = JsonNode.Parse(PipeMessageCodec.Serialize(new StatusMessage
        {
            State = BoothState.Printing,
            SessionId = "ses_1",
            LiveSince = Time,
            Devices = [new StatusDevice { Role = DeviceRole.Printer, Driver = "spooler", Model = "DS-RX1", Health = HealthState.Ok, Code = "low" }],
            Media = new StatusMedia { SheetsRemaining = 10, Low = true },
            Outbox = new StatusOutbox { Outbox = 1, Uploads = 2, Print = 3 },
            ConfigVersion = 43
        }))!;
        Assert.Equal("status", status["t"]!.GetValue<string>());
        Assert.Equal("printing", status["state"]!.GetValue<string>());
        Assert.Equal("ses_1", status["session_id"]!.GetValue<string>());
        Assert.Equal("2027-01-10T08:00:00Z", status["live_since"]!.GetValue<string>());
        Assert.Equal("printer", status["devices"]![0]!["role"]!.GetValue<string>());
        Assert.Equal("ok", status["devices"]![0]!["health"]!.GetValue<string>());
        Assert.Equal("DS-RX1", status["devices"]![0]!["model"]!.GetValue<string>());
        Assert.Equal("low", status["devices"]![0]!["code"]!.GetValue<string>());
        Assert.Equal(10, status["media"]!["sheets_remaining"]!.GetValue<int>());
        Assert.True(status["media"]!["low"]!.GetValue<bool>());
        Assert.Equal(1, status["outbox"]!["outbox"]!.GetValue<int>());
        Assert.Equal(2, status["outbox"]!["uploads"]!.GetValue<int>());
        Assert.Equal(3, status["outbox"]!["print"]!.GetValue<int>());
        Assert.Equal(43, status["config_version"]!.GetValue<int>());
    }

    [Fact]
    public void WireFixturesForEachType()
    {
        var cases = new (PipeMessage Message, string Type, string Json)[]
        {
            (new HelloMessage { Version = "1.4.27", Pid = 7 }, "hello", """{"t":"hello","version":"1.4.27","pid":7}"""),
            (new AckMessage { Id = "cmd_1", Status = AckStatus.Rejected, Detail = "busy" }, "ack", """{"t":"ack","id":"cmd_1","status":"rejected","detail":"busy"}"""),
            (new EnrollMessage { Code = "ABCDEFGH" }, "enroll", """{"t":"enroll","code":"ABCDEFGH"}"""),
            (new CommandMessage { Id = "cmd_1", Kind = "doctor", Args = JsonDocument.Parse("{}").RootElement.Clone() }, "command", """{"t":"command","id":"cmd_1","kind":"doctor","args":{}}"""),
            (new ConfigAvailableMessage { Version = 43 }, "config_available", """{"t":"config_available","version":43}"""),
            (new UpdateStatusMessage { State = "idle", Target = null }, "update_status", """{"t":"update_status","state":"idle","target":null}"""),
            (new ExitMessage { Reason = ExitReason.Update }, "exit", """{"t":"exit","reason":"update"}"""),
            (new EnrollResultMessage { Ok = true, BoothId = "bth_01" }, "enroll_result", """{"t":"enroll_result","ok":true,"booth_id":"bth_01"}"""),
            (new EnrollResultMessage { Ok = false, Error = "code expired or used" }, "enroll_result", """{"t":"enroll_result","ok":false,"error":"code expired or used"}""")
        };
        foreach (var (message, type, json) in cases)
        {
            Assert.Equal(type, JsonNode.Parse(PipeMessageCodec.Serialize(message))!["t"]!.GetValue<string>());
            Assert.True(JsonNode.DeepEquals(JsonNode.Parse(json), JsonNode.Parse(PipeMessageCodec.Serialize(message))));
        }
    }

    [Theory]
    [InlineData(null)]
    [InlineData("")]
    [InlineData("   ")]
    [InlineData("not json")]
    [InlineData("null")]
    [InlineData("[]")]
    [InlineData("42")]
    [InlineData("{}")]
    [InlineData("""{"t":"unknown"}""")]
    [InlineData("""{"t":"hello","version":"1.4.27"}""")]
    [InlineData("""{"t":"hello","version":"","pid":1}""")]
    [InlineData("""{"t":"hello","version":"1.4.27","pid":0}""")]
    [InlineData("""{"t":"hello","version":"1.4.27","pid":"1"}""")]
    [InlineData("""{"t":"hello","version":"1.4.27","pid":999999999999999999999}""")]
    [InlineData("""{"t":"hello","version":"1.4.27","pid":1,"extra":true} trailing""")]
    [InlineData("{\"t\":\"hello\",\"version\":\"1.4.27\",\"pid\":1}\n{\"t\":\"hello\",\"version\":\"1.4.27\",\"pid\":2}")]
    [InlineData("""{"t":"status","state":"idle"}""")]
    [InlineData("""{"t":"status","state":"bogus","devices":[],"media":{"sheets_remaining":0,"low":false},"outbox":{"outbox":0,"uploads":0,"print":0},"config_version":0}""")]
    [InlineData("""{"t":"ack","id":"cmd_1","status":"done"}""")]
    [InlineData("""{"t":"ack","id":"","status":"done","detail":""}""")]
    [InlineData("""{"t":"enroll","code":""}""")]
    [InlineData("""{"t":"command","id":"cmd_1","kind":"doctor"}""")]
    [InlineData("""{"t":"command","id":"cmd_1","kind":"doctor","args":[]}""")]
    [InlineData("""{"t":"config_available"}""")]
    [InlineData("""{"t":"update_status","state":"idle"}""")]
    [InlineData("""{"t":"exit","reason":"reboot"}""")]
    [InlineData("""{"t":"enroll_result"}""")]
    [InlineData("""{"t":"enroll_result","ok":true}""")]
    [InlineData("""{"t":"enroll_result","ok":false}""")]
    public void RejectsMalformedLinesWithoutThrowing(string? line)
    {
        Assert.False(PipeMessageCodec.TryParse(line, out var message));
        Assert.Null(message);
        Assert.Null(PipeMessageCodec.Parse(line));
    }

    [Fact]
    public void RejectsMissingRequiredFieldsAndKeepsOptionalOnesAbsent()
    {
        Assert.False(PipeMessageCodec.TryParse("""{"t":"status","devices":[],"media":{"sheets_remaining":0,"low":false},"outbox":{"outbox":0,"uploads":0,"print":0},"config_version":0}""", out _));
        Assert.False(PipeMessageCodec.TryParse("""{"t":"status","state":"idle","devices":[],"outbox":{"outbox":0,"uploads":0,"print":0},"config_version":0}""", out _));
        var idle = PipeMessageCodec.Parse("""{"t":"status","state":"idle","devices":[],"media":{"sheets_remaining":0,"low":false},"outbox":{"outbox":0,"uploads":0,"print":0},"config_version":0}""");
        Assert.IsType<StatusMessage>(idle);
        var text = PipeMessageCodec.Serialize(idle!);
        Assert.DoesNotContain("session_id", text);
        Assert.DoesNotContain("live_since", text);
        Assert.Contains("\"outbox\"", text);
    }

    [Fact]
    public void IgnoresUnknownAdditiveFieldsAndAcceptsCrLf()
    {
        var parsed = PipeMessageCodec.Parse("""{"t":"hello","version":"1.4.27","pid":7,"future":"value"}""" + "\r\n");
        var hello = Assert.IsType<HelloMessage>(parsed);
        Assert.Equal("1.4.27", hello.Version);
        Assert.Equal(7, hello.Pid);
    }

    [Fact]
    public void StatusCarriesOptionalInventoryAndOmitsItWhenAbsent()
    {
        const string withInventory = """{"t":"status","state":"idle","devices":[],"media":{"sheets_remaining":1,"low":false},"outbox":{"outbox":0,"uploads":0,"print":0},"config_version":2,"inventory_hash":"sha256:abc","inventory":[{"role":"printer","queue":"DS-RX1"}]}""";
        var status = Assert.IsType<StatusMessage>(PipeMessageCodec.Parse(withInventory));
        Assert.Equal("sha256:abc", status.InventoryHash);
        Assert.Equal(JsonValueKind.Array, status.Inventory!.Value.ValueKind);
        var roundTrip = PipeMessageCodec.Parse(PipeMessageCodec.Serialize(status));
        Assert.Equal("sha256:abc", Assert.IsType<StatusMessage>(roundTrip).InventoryHash);

        const string withoutInventory = """{"t":"status","state":"idle","devices":[],"media":{"sheets_remaining":1,"low":false},"outbox":{"outbox":0,"uploads":0,"print":0},"config_version":2}""";
        var plain = Assert.IsType<StatusMessage>(PipeMessageCodec.Parse(withoutInventory));
        Assert.Null(plain.InventoryHash);
        Assert.Null(plain.Inventory);
        string serialized = PipeMessageCodec.Serialize(plain);
        Assert.DoesNotContain("inventory", serialized);

        Assert.False(PipeMessageCodec.TryParse("""{"t":"status","state":"idle","devices":[],"media":{"sheets_remaining":1,"low":false},"outbox":{"outbox":0,"uploads":0,"print":0},"config_version":2,"inventory_hash":""}""", out _));
        Assert.False(PipeMessageCodec.TryParse("""{"t":"status","state":"idle","devices":[],"media":{"sheets_remaining":1,"low":false},"outbox":{"outbox":0,"uploads":0,"print":0},"config_version":2,"inventory":"bad"}""", out _));
    }
}
