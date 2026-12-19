public class IngestTests : Domain
{
    private readonly Ingest scanner;
    private static readonly byte[] Frame = [255, 216, 255, 192, 0, 11, 8, 0, 3, 0, 4, 1, 1, 17, 0, 255, 217];
    public IngestTests() => scanner = new(Db, Root);
    private string Write(string path, byte[]? bytes = null)
    {
        var file = PathOf(path);
        Directory.CreateDirectory(Path.GetDirectoryName(file)!);
        File.WriteAllBytes(file, bytes ?? Frame);
        File.SetLastWriteTimeUtc(file, Time.GetUtcNow().UtcDateTime);
        return file;
    }
    private int Poll(int ms) => scanner.Sweep(Time.GetUtcNow().AddMilliseconds(ms));

    [Fact]
    public void WaitForStableAndEoi()
    {
        var session = Start();
        Assert.Equal(0, Poll(0));
        Write("hot/x.JPG", Frame[..^2]);
        Write("hot/y.jpg.part");
        Write("hot/z.png");
        Assert.Equal(0, Poll(0));
        Assert.Equal(0, Poll(500));
        Write("hot/x.JPG");
        Assert.Equal(0, Poll(1000));
        Assert.Equal(0, Poll(1499));
        Assert.Equal(1, Poll(1500));
        var p = Assert.Single(Db.Photos(session));
        Assert.Equal((4, 3), (p.Width, p.Height));
        Assert.Equal($"sessions/{session}/{Time.Seconds}-{p.Hash[..12]}.JPG", p.Path);
        Assert.True(File.Exists(PathOf(p.Path)));
        Assert.Equal(2, Directory.GetFiles(PathOf("hot")).Length);
    }

    [Theory]
    [InlineData(20)]
    [InlineData(21)]
    public void StragglerOrOrphan(int delay)
    {
        var session = Start();
        Db.Close(session);
        Time.Seconds += delay;
        Write("hot/test.jpeg");
        Poll(0);
        Assert.Equal(1, Poll(500));
        var p = Assert.Single(Db.Photos(delay == 20 ? session : null));
        Assert.StartsWith(delay == 20 ? "sessions/" : "unassigned/", p.Path);
    }

    [Fact]
    public void RecoveryAndDuplicateSafety()
    {
        var id = Start();
        var held = Write($"sessions/{id}/a.jpg");
        var bad = Write("unassigned/b.jpg", [255, 216, 255, 217]);
        Assert.Equal(1, scanner.Recover());
        Assert.Equal(0, scanner.Recover());
        Assert.True(File.Exists(bad));
        Assert.Single(Db.Photos(id));
        var file = Write("hot/new.jpg");
        Poll(0); Poll(500);
        Assert.False(File.Exists(file));
        File.Delete(held);
        Write("hot/new.jpg");
        Poll(1000); Poll(1500);
        Assert.True(File.Exists(file));
        Db.Execute("UPDATE photos SET purged_at=1");
        Poll(2000);
        Assert.False(File.Exists(file));
    }
}
