using System.Text.Json.Nodes;
using System.Text.RegularExpressions;
using Bykami.Booth.Core.Devices;

public class OutboxEmissionTests : Fixture
{
    private static readonly Regex Identifier = new(@"^[a-zA-Z0-9_.:+-]{1,100}$", RegexOptions.CultureInvariant);

    private string StartSession(int copies = 1)
    {
        string session = Db.Start("outlet", Catalog.Embedded().Only with { PrintCopies = copies }, new SimPayment(Time));
        Db.MarkPaid(session);
        Db.LoadRoll();
        return session;
    }

    private string SubmitAndClaim(string session, Layout layout = Layout.FourR, int copies = 1)
    {
        string job = Db.Submit(session, new PrintRequest("sheets/test.jpg", layout, copies, false));
        Assert.Equal(job, Db.Claim());
        return job;
    }

    [Fact]
    public void DisabledEventsLeaveOutboxEmpty()
    {
        string session = StartSession();
        string job = SubmitAndClaim(session);
        Db.Complete(job);
        Db.Close(session);
        Assert.Equal(0, Db.Number("SELECT count(*) FROM outbox"));
    }

    [Fact]
    public void PrintAndSessionEventsHaveApiShapedPiiFreePayloads()
    {
        Db.EventsEnabled = true;
        string session = StartSession(copies: 2);
        string job = SubmitAndClaim(session, Layout.Strip2x6, 2);
        Db.Complete(job);
        var doneRows = Db.DueOutbox("event", Time.Seconds + 1);
        var done = JsonNode.Parse(Assert.Single(doneRows).Payload)!.AsObject();
        Assert.Matches(Identifier, done["id"]!.GetValue<string>());
        Assert.Equal("print.done", done["kind"]!.GetValue<string>());
        Assert.Equal("2023-11-14T22:13:20Z", done["at"]!.GetValue<string>());
        Assert.Equal(session, done["session_id"]!.GetValue<string>());
        Assert.Equal("strip2x6", done["data"]!["layout"]!.GetValue<string>());
        Assert.Equal(2, done["data"]!["copies"]!.GetValue<int>());
        Assert.Equal(new[] { "copies", "layout" },
            done["data"]!.AsObject().Select(pair => pair.Key).OrderBy(key => key, StringComparer.Ordinal).ToArray());

        Db.Close(session);
        Db.Close(session);
        var closedRows = Db.Query("""
            SELECT payload FROM outbox WHERE kind='event' AND json_extract(payload,'$.kind')='session.closed'
            """, r => r.GetString(0));
        var closed = JsonNode.Parse(Assert.Single(closedRows))!.AsObject();
        Assert.Equal("session.closed", closed["kind"]!.GetValue<string>());
        Assert.Equal(session, closed["session_id"]!.GetValue<string>());
        Assert.Empty(closed["data"]!.AsObject());
        Assert.Equal(2, Db.Number("SELECT count(*) FROM outbox WHERE kind='event'"));
    }

    [Fact]
    public void FailedPrintEmitsSanitizedReasonAndRecoveryInterruptedEvent()
    {
        Db.EventsEnabled = true;
        string session = StartSession();
        string job = SubmitAndClaim(session, Layout.SixByEight, 1);
        Db.Fail(job, "paper jam");
        var failedRows = Db.DueOutbox("event", Time.Seconds + 1);
        var failed = JsonNode.Parse(Assert.Single(failedRows).Payload)!.AsObject();
        Assert.Equal("print.failed", failed["kind"]!.GetValue<string>());
        Assert.Equal(session, failed["session_id"]!.GetValue<string>());
        Assert.Equal("6x8", failed["data"]!["layout"]!.GetValue<string>());
        Assert.Equal(1, failed["data"]!["copies"]!.GetValue<int>());
        string reason = failed["data"]!["reason"]!.GetValue<string>();
        Assert.Equal("paper_jam", reason);
        Assert.Matches(Identifier, reason);

        Db.Close(session);
        string second = StartSession();
        SubmitAndClaim(second);
        Db.RecoverPrints();
        var recovered = Db.Query("""
            SELECT payload FROM outbox WHERE kind='event' AND json_extract(payload,'$.kind')='print.failed'
            AND json_extract(payload,'$.data.reason')='interrupted'
            """, r => r.GetString(0));
        var interrupted = JsonNode.Parse(Assert.Single(recovered))!.AsObject();
        Assert.Equal(second, interrupted["session_id"]!.GetValue<string>());
        Assert.Equal("4r", interrupted["data"]!["layout"]!.GetValue<string>());
    }
}
