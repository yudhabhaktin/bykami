using System.Threading.Channels;

public class ClipTests : Fixture
{
    [Theory]
    [InlineData(true)]
    [InlineData(false)]
    public void DeliveryBeforeFilingAndRetention(bool enabled)
    {
        string session = Db.Start("outlet", Catalog.Embedded().Only, new SimPayment(Time));
        Db.MarkPaid(session);
        Db.Record(new(session, "hash", "sessions/a.jpg", 10, 1, 1, Time.Seconds));
        Db.SetDerived("hash", "derived/a.jpg");
        string photo = Db.PhotoId("hash")!;
        Assert.NotEqual("hash", photo);
        string dir = Clip.DirFor(session, photo);
        string gif = dir + "/clip.gif";
        Assert.Equal(1, Db.EnqueueDeliveryUploads(session, Root, ["derived/a.jpg"], enabled));
        Db.CompleteOutbox(Assert.Single(Db.DueOutbox("upload", Time.Seconds)).Id, Time.Seconds);
        Db.Close(session);
        Assert.Throws<SqliteException>(() => Db.Record(photo, session, dir, 0, Time.Seconds));
        Assert.Throws<SqliteException>(() => Db.Record("missing", session, dir, 2, Time.Seconds));
        Assert.True(Db.Record(photo, session, dir, 2, Time.Seconds));
        Assert.False(Db.Record(photo, session, dir, 3, Time.Seconds));
        var clip = Assert.Single(Db.Unrendered(1));
        Assert.Equal(2, clip.Frames);
        Assert.Equal(clip, Db.ByPhoto(photo));
        Assert.Throws<SqliteException>(() => Db.Execute("UPDATE clips SET gif_path=$0", gif));
        Directory.CreateDirectory(PathOf(dir));
        foreach (var file in new[] { gif, dir + "/0001.jpg", dir + "/0002.jpg" })
        {
            File.WriteAllText(PathOf(file), "data");
            File.SetLastWriteTimeUtc(PathOf(file), Time.GetUtcNow().UtcDateTime);
        }
        Db.SetGif(clip.Id, gif, Time.Seconds);
        Db.SetGif(clip.Id, gif, Time.Seconds);
        Assert.Empty(Db.Unrendered(1));
        Assert.Equal(Time.Seconds, Assert.Single(Db.Rendered(session)).GifAt);
        Assert.Equal(0, Db.EnqueueDeliveryUploads(session, Root, ["derived/a.jpg"], enabled));
        Assert.Equal(enabled ? 1 : 0, Db.PendingUploads);
        Time.Seconds += 7 * 86400;
        if (enabled)
        {
            Db.Purge(Root);
            Assert.True(File.Exists(PathOf(gif)));
            Assert.False(File.Exists(PathOf(dir + "/0001.jpg")));
            Assert.Null(Db.ByPhoto(photo)!.PurgedAt);
            Db.CompleteOutbox(Assert.Single(Db.DueOutbox("upload", Time.Seconds)).Id, Time.Seconds);
        }
        Db.Purge(Root);
        Assert.False(Directory.Exists(PathOf(dir)));
        Assert.Equal(Time.Seconds, Db.ByPhoto(photo)!.PurgedAt);
        Assert.Empty(Db.Rendered(session));
    }

    [Fact]
    public async Task PreviewAndOverlappingWindowsShareOneEnumeration()
    {
        var start = Time.GetUtcNow();
        var view = new LiveView();
        int runs = 0;
        async IAsyncEnumerable<LiveFrame> Frames()
        {
            runs++;
            await Task.Yield();
            for (int i = -1; i <= 155; i++)
                yield return new(new byte[] { (byte)i }, start.AddMilliseconds(i * 33 + i % 3));
        }
        var full = view.RecordAsync(start, TestContext.Current.CancellationToken);
        var partial = view.RecordAsync(start.AddSeconds(5), TestContext.Current.CancellationToken);
        await view.PumpAsync(Frames(), TestContext.Current.CancellationToken);
        Assert.Equal(1, runs);
        Assert.Equal(100, (await full).Count);
        Assert.Equal(3, (await partial).Count);
        Assert.Equal(155, (await view.Preview.ReadAsync(TestContext.Current.CancellationToken)).Jpeg.Span[0]);
    }

    [Fact]
    public async Task CancellationKeepsOnlyDistinctSlotsAlreadySeen()
    {
        var view = new LiveView();
        var source = Channel.CreateUnbounded<LiveFrame>();
        using var stop = new CancellationTokenSource();
        var recording = view.RecordAsync(Time.GetUtcNow(), stop.Token);
        var pump = view.PumpAsync(source.Reader.ReadAllAsync(TestContext.Current.CancellationToken), TestContext.Current.CancellationToken);
        foreach (int ms in new[] { 1, 49, 101, 90 })
        {
            source.Writer.TryWrite(new(new byte[] { 1 }, Time.GetUtcNow().AddMilliseconds(ms)));
            await view.Preview.ReadAsync(TestContext.Current.CancellationToken);
        }
        stop.Cancel();
        Assert.Equal(2, (await recording).Count);
        source.Writer.Complete();
        await pump;
    }
}
