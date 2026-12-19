global using Bykami.Booth.Core.Devices;

public abstract class Domain : Fixture
{
    protected static readonly Package Mini = new("mini", "Single Session", 45000, 5, 15, "gacoan-1-taplak", 1);
    protected readonly SimPayment Sim;
    protected Domain() => Sim = new(Time);
    protected string Start(bool paid = true, int limit = 15, int copies = 1)
    {
        var id = Db.Start("bench", Mini with { TakeLimit = limit, PrintCopies = copies }, Sim);
        if (paid) Db.MarkPaid(id);
        return id;
    }
}

public class DomainTests : Domain
{
    [Fact]
    public void CatalogAndSnapshot()
    {
        var catalog = new Catalog([Mini]);
        Assert.Equal(Mini, catalog.Only);
        Assert.Equal(Mini, catalog.Get("mini"));
        Assert.Throws<KeyNotFoundException>(() => catalog.Get("unknown"));
        Assert.Throws<ArgumentException>(() => new Catalog([Mini with { PriceIdr = 0 }]));
        var id = Start(limit: 0);
        Assert.Equal(15, Db.Number("SELECT take_limit FROM sessions"));
        Assert.Equal(Mini.TemplateId, Db.Text("SELECT template_id FROM sessions"));
        Assert.Equal(Mini.Name, Db.Text("SELECT package_name FROM sessions"));
        Assert.NotEqual(id, Db.ShareToken(id));
        Assert.Equal(id, Db.ByShareToken(Db.ShareToken(id)!));
    }

    [Fact]
    public void OneLiveAndAbandon()
    {
        Assert.Throws<InvalidOperationException>(() => Db.Start("bench", Mini, null));
        var id = Start(false);
        Assert.Throws<AlreadyOpenException>(() => Start());
        Assert.Throws<InvalidOperationException>(() => Db.Close(id));
        Db.Abandon(id);
        Db.MarkPaid(id);
        Assert.Equal("abandoned", Db.State(id));
        var paid = Start();
        Assert.Throws<AlreadyOpenException>(() => Start());
        Assert.Throws<InvalidOperationException>(() => Db.Abandon(paid));
        Assert.Equal(paid, Db.Live);
    }

    [Fact]
    public void IdempotentTransitionsAndGrace()
    {
        var id = Start();
        long t = Time.Seconds++;
        Db.MarkPaid(id);
        Assert.Equal(t, Db.Number("SELECT paid_at FROM sessions"));
        Assert.Null(Db.Attribute(t - 1));
        Db.Close(id);
        Time.Seconds++;
        Db.Close(id);
        Assert.Null(Db.Attribute(t - 1));
        Assert.Equal(id, Db.Attribute(t + 21));
        Assert.Null(Db.Attribute(t + 22));
        var next = Start();
        Assert.Equal(next, Db.Attribute(t + 2));
        Assert.Equal(id, Db.Attribute(t + 1));
    }

    [Fact]
    public void TakesAndDeduplication()
    {
        string id = Start(limit: 2);
        Photo first = new(id, "z", "first", 3, 1, 1, Time.Seconds);
        Assert.True(Db.Record(first));
        Assert.False(Db.Record(first));
        Assert.Equal(Shutter.Ready, Db.MayFire(id));
        Db.Record(first with { Hash = "a", Path = "second" });
        Assert.Equal(Shutter.TakeLimit, Db.MayFire(id));
        Assert.Equal(new[] { "z", "a" }, Db.Photos(id).Select(p => p.Hash));
    }

    [Theory]
    [InlineData(ChargeState.Settled)]
    [InlineData(ChargeState.Failed)]
    [InlineData(ChargeState.Expired)]
    public async Task SettlementIsPulledAndFinal(ChargeState result)
    {
        var id = Start(false);
        await Assert.ThrowsAsync<ArgumentOutOfRangeException>(() => Db.CreateAsync(id, 0, Sim, ct: TestContext.Current.CancellationToken));
        var p = await Db.CreateAsync(id, 45000, Sim, ct: TestContext.Current.CancellationToken);
        Assert.Matches("^[0-9a-f]{32}$", p.Id);
        Assert.Contains("SIMULATED", p.Qr);
        Assert.Equal(Time.Seconds + 300, p.Expires);
        await Assert.ThrowsAsync<KeyNotFoundException>(() => Db.RefreshAsync(p.Id, new SimPayment(Time), ct: TestContext.Current.CancellationToken));
        Assert.Equal(ChargeState.Pending, Db.PaymentById(p.Id).State);
        if (result == ChargeState.Expired) Time.Seconds += 300;
        else Sim.Resolve(p.ExternalId, result);
        Assert.Equal(Shutter.NotPaid, Db.MayFire(id));
        var final = await Db.RefreshAsync(p.Id, Sim, ct: TestContext.Current.CancellationToken);
        Assert.Equal(result, final.State);
        Sim.Resolve(p.ExternalId, ChargeState.Settled);
        Assert.Equal(final, await Db.RefreshAsync(p.Id, Sim, ct: TestContext.Current.CancellationToken));
        Assert.Equal(result == ChargeState.Settled ? Shutter.Ready : Shutter.NotPaid, Db.MayFire(id));
    }

    [Fact]
    public async Task LatestAndAutoSettle()
    {
        var id = Start(false);
        var sim = new SimPayment(Time, TimeSpan.FromSeconds(2));
        var first = await Db.CreateAsync(id, 45000, sim, ct: TestContext.Current.CancellationToken);
        var last = await Db.CreateAsync(id, 45000, sim, ct: TestContext.Current.CancellationToken);
        Assert.Equal(last, Db.Latest(id));
        Assert.Throws<SqliteException>(() => Db.Execute("UPDATE payments SET external_id=$0", first.ExternalId));
        Time.Seconds += 2;
        Assert.Equal(ChargeState.Settled, (await Db.RefreshAsync(last.Id, sim, ct: TestContext.Current.CancellationToken)).State);
    }

    [Theory]
    [InlineData("UPDATE sessions SET closed_at=1")]
    [InlineData("UPDATE sessions SET state='open'")]
    [InlineData("UPDATE sessions SET phone='dummy'")]
    [InlineData("UPDATE sessions SET marketing_consent=2")]
    [InlineData("INSERT INTO payments(id,session_id,provider,external_id,amount_idr,state,created_at,expires_at) SELECT 'x',id,'sim','y',0,'pending',1,2 FROM sessions")]
    public void Constraints(string sql)
    {
        Start(false);
        Assert.Equal(0, Db.Number("SELECT marketing_consent FROM sessions"));
        Assert.Throws<SqliteException>(() => Db.Execute(sql));
    }
}
