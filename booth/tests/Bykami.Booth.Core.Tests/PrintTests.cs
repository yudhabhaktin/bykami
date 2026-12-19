public class PrintTests : Domain
{
    private static readonly PrintRequest Job = new("sheets/test.jpg", Layout.FourR, 1, false);
    [Theory]
    [InlineData(Layout.FourR, 3, 3)]
    [InlineData(Layout.Strip2x6, 2, 2)]
    [InlineData(Layout.SixByEight, 3, 6)]
    public void Layouts(Layout layout, int fed, int cost)
    {
        var spec = PrintSpec.For(layout);
        Assert.Equal(fed, spec.Fed(3));
        Assert.Equal(cost, spec.Sheets(3));
        Assert.Equal(0, spec.Sheets(-1));
        Assert.True(spec.Fits(spec.Width * 2, spec.Height * 2, 600, 600));
        Assert.False(spec.Fits(300, 300, 300, 300));
        Assert.True(spec.Fits(0, 0, 0, 0));
    }
    [Fact]
    public void QueueAndStock()
    {
        var id = Start(copies: 3);
        Assert.Throws<InvalidOperationException>(() => PrintSpec.QueueFor(true, "standard", null));
        Assert.Throws<InvalidOperationException>(() => Db.Submit(id, Job));
        Db.LoadRoll(2);
        Assert.Throws<ArgumentException>(() => Db.Submit(id, Job with { SheetPath = "" }));
        Assert.Throws<ArgumentOutOfRangeException>(() => Db.Submit(id, Job with { Layout = (Layout)42 }));
        var one = Db.Submit(id, Job);
        var two = Db.Submit(id, Job);
        Assert.Throws<InvalidOperationException>(() => Db.Submit(id, Job));
        Assert.Equal(one, Db.Claim());
        Db.Attach(one, new("standard", 42));
        Assert.Equal(42, Db.Interrupted()[one].JobId);
        Assert.Equal(Job.SheetPath, Db.Text("SELECT sheet_path FROM print_jobs WHERE id=$0", one));
        Db.Complete(one);
        Db.Complete(one);
        Assert.Equal(1, Db.Remaining);
        Assert.Equal(two, Db.Claim());
        Db.Fail(two, "missing sheet");
        Assert.Equal(1, Db.Remaining);
        Assert.Equal(1, Db.CopiesForSession(id));
        Assert.Equal("missing sheet", Db.Text("SELECT error FROM print_jobs WHERE id=$0", two));
    }
    [Fact]
    public async Task AllowanceAndPendingReprint()
    {
        var ct = TestContext.Current.CancellationToken;
        Db.LoadRoll();
        var id = Start();
        await Assert.ThrowsAsync<InvalidOperationException>(() => Db.CreateAsync(id, 10000, Sim, true, ct));
        Db.Submit(id, Job);
        Db.Fail(Db.Claim()!, "jam");
        Db.Submit(id, Job);
        Db.Complete(Db.Claim()!);
        var p = await Db.CreateAsync(id, 10000, Sim, true, ct);
        Assert.Equal(p, await Db.CreateAsync(id, 10000, Sim, true, ct));
        Assert.Throws<InvalidOperationException>(() => Db.Submit(id, Job));
        Sim.Resolve(p.ExternalId, ChargeState.Settled);
        await Db.RefreshAsync(p.Id, Sim, ct);
        Assert.Equal(2, Db.Allowance(id));
        Db.Submit(id, Job);
        Assert.Throws<InvalidOperationException>(() => Db.Submit(id, Job));
    }
    [Fact]
    public void AppendOnly()
    {
        Db.LoadRoll();
        Assert.Throws<ArgumentException>(() => Db.Adjust(-1, " "));
        Db.Adjust(-1, "test print");
        Assert.Equal(699, Db.Remaining);
        Assert.Throws<SqliteException>(() => Db.Execute("UPDATE media_entries SET sheets=1"));
        Assert.Throws<SqliteException>(() => Db.Execute("DELETE FROM media_entries"));
        Assert.Throws<SqliteException>(() => Db.Execute("INSERT INTO media_entries VALUES('a','consume',-1,NULL,NULL,1)"));
        Assert.Throws<SqliteException>(() => Db.Execute("INSERT INTO media_entries VALUES('a','load',-1,NULL,NULL,1)"));
        Db.Submit(Start(), Job);
        Assert.Throws<SqliteException>(() => Db.Execute("UPDATE print_jobs SET state='failed'"));
    }
}
