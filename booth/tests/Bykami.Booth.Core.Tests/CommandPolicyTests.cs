using Bykami.Booth.Core;
using Bykami.Booth.Core.Protocol;
using Xunit;

public class CommandPolicyTests
{
    [Theory]
    [InlineData("reload_config", CommandAction.ReloadConfig)]
    [InlineData("doctor", CommandAction.Doctor)]
    [InlineData("collect_diagnostics", CommandAction.CollectDiagnostics)]
    [InlineData("clear_cache", CommandAction.ClearCache)]
    [InlineData("restart_app", CommandAction.RestartApp)]
    public void KnownCommandsMapToActions(string kind, CommandAction expected)
    {
        var decision = CommandPolicy.Classify(kind);
        Assert.Equal(expected, decision.Action);
        Assert.Null(decision.ImmediateStatus);
        Assert.Null(decision.Detail);
    }

    [Fact]
    public void UnimplementedAndUnknownCommandsAreRejectedWithDetail()
    {
        var resync = CommandPolicy.Classify("resync_frames");
        Assert.Equal(CommandAction.ResyncFrames, resync.Action);
        Assert.Equal(AckStatus.Rejected, resync.ImmediateStatus);
        Assert.Contains("6b", resync.Detail);

        var reboot = CommandPolicy.Classify("reboot");
        Assert.Equal(CommandAction.Reboot, reboot.Action);
        Assert.Equal(AckStatus.Rejected, reboot.ImmediateStatus);
        Assert.Contains("6c", reboot.Detail);

        var unknown = CommandPolicy.Classify("not_a_command");
        Assert.Equal(CommandAction.Unknown, unknown.Action);
        Assert.Equal(AckStatus.Rejected, unknown.ImmediateStatus);
        Assert.Contains("not_a_command", unknown.Detail);

        var blank = CommandPolicy.Classify("  ");
        Assert.Equal(CommandAction.Unknown, blank.Action);
        Assert.Equal(AckStatus.Rejected, blank.ImmediateStatus);
        Assert.False(string.IsNullOrWhiteSpace(blank.Detail));
        Assert.Equal(CommandAction.Unknown, CommandPolicy.Classify(null).Action);
    }

    [Fact]
    public void AckMappingCarriesIdStatusAndDetail()
    {
        foreach (var status in new[] { AckStatus.Done, AckStatus.Failed, AckStatus.Rejected })
        {
            var ack = CommandPolicy.Ack("cmd_1", status, "detail");
            Assert.Equal("cmd_1", ack.Id);
            Assert.Equal(status, ack.Status);
            Assert.Equal("detail", ack.Detail);
            Assert.Equal(status switch
            {
                AckStatus.Done => "done",
                AckStatus.Failed => "failed",
                AckStatus.Rejected => "rejected",
                _ => "failed"
            }, CommandPolicy.StatusText(status));
        }
        Assert.ThrowsAny<ArgumentException>(() => CommandPolicy.Ack("", AckStatus.Done, "x"));
        var parsed = Assert.IsType<AckMessage>(PipeMessageCodec.Parse(PipeMessageCodec.Serialize(
            CommandPolicy.Ack("cmd_2", AckStatus.Rejected, "tidak dikenal"))));
        Assert.Equal("cmd_2", parsed.Id);
        Assert.Equal(AckStatus.Rejected, parsed.Status);
        Assert.Equal("tidak dikenal", parsed.Detail);
    }
}

public class CommandsSeenTests : Fixture
{
    [Fact]
    public void ExecutedCommandIdsAreRecordedOnce()
    {
        var t = new DateTimeOffset(2027, 1, 10, 8, 0, 0, TimeSpan.Zero);
        Assert.False(Db.CommandSeen("cmd_1"));
        Assert.True(Db.TryBeginCommand("cmd_1", t));
        Assert.False(Db.TryBeginCommand("cmd_1", t.AddSeconds(1)));
        Assert.True(Db.CommandSeen("cmd_1"));
        Assert.Equal(1, Db.Number("SELECT count(*) FROM commands_seen"));
        Assert.Null(Db.Text("SELECT status FROM commands_seen WHERE id='cmd_1'"));

        Db.FinishCommand("cmd_1", "done", t.AddSeconds(2));
        Assert.Equal("done", Db.Text("SELECT status FROM commands_seen WHERE id='cmd_1'"));
        Assert.Equal(t.AddSeconds(2).ToUnixTimeSeconds(),
            Db.Number("SELECT finished_at FROM commands_seen WHERE id='cmd_1'"));
        Assert.Throws<KeyNotFoundException>(() => Db.FinishCommand("missing", "done", t));
    }
}
