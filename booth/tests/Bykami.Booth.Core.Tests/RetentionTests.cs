public class RetentionTests : Fixture
{
    private void Old(string name)
    {
        Directory.CreateDirectory(Path.GetDirectoryName(PathOf(name))!);
        File.WriteAllText(PathOf(name), "data");
        File.SetLastWriteTimeUtc(PathOf(name), Time.GetUtcNow().UtcDateTime);
    }
    [Fact]
    public void DerivativeSurvivesUntilServerAcknowledgement()
    {
        Old("unassigned/a.jpg");
        Old("derived/session/a.jpg");
        Db.Record(new(null, "a", "unassigned/a.jpg", 4, 1, 1, Time.Seconds));
        Db.SetDerived("a", "derived/session/a.jpg");
        Time.Seconds += 7 * 86400;
        Db.Purge(Root);
        Assert.False(File.Exists(PathOf("unassigned/a.jpg")));
        Assert.Equal(Time.Seconds, Db.Number("SELECT purged_at FROM photos"));
        Assert.True(File.Exists(PathOf("derived/session/a.jpg")));
        Db.AcknowledgeUpload("a");
        Db.Purge(Root);
        Assert.False(Directory.Exists(PathOf("derived/session")));
        Assert.Single(Db.Photos(null));
    }

    [Fact]
    public void MissingOriginalAndIndependentFileAges()
    {
        Db.Record(new(null, "a", "unassigned/gone.jpg", 4, 1, 1, Time.Seconds));
        Db.Execute("INSERT INTO clips(id,photo_id,dir,frames,captured_at) SELECT 'c',id,'clips/c',1,captured_at FROM photos");
        Db.Execute("""INSERT INTO outbox(id,kind,payload,created_at) VALUES('x','upload','{"path":"clips/c/movie.gif"}',1)""");
        Old("clips/c/frame.jpg");
        Old("clips/c/movie.gif");
        Old("sheets/a.jpg");
        Old("sheets/a.gif");
        Old("derived/unused.jpg");
        Time.Seconds += 8 * 86400;
        Old("sheets/new.jpg");
        Db.Purge(Root);
        Assert.Equal(Time.Seconds, Db.Number("SELECT purged_at FROM photos"));
        Assert.True(File.Exists(PathOf("clips/c/movie.gif")));
        Assert.False(File.Exists(PathOf("clips/c/frame.jpg")));
        Assert.Equal(PathOf("sheets/new.jpg"), Assert.Single(Directory.GetFiles(PathOf("sheets"))));
        Assert.Empty(Directory.GetFiles(PathOf("derived")));
        Db.Execute("UPDATE outbox SET sent_at=1");
        Db.Purge(Root);
        Assert.Equal(Time.Seconds, Db.Number("SELECT purged_at FROM clips"));
        Assert.False(Directory.Exists(PathOf("clips/c")));
    }

    [Fact]
    public void SentUploadRowUnblocksDerivativeEvenWithoutAcknowledgement()
    {
        Old("unassigned/a.jpg");
        Old("derived/session/a.jpg");
        Db.Record(new(null, "a", "unassigned/a.jpg", 4, 1, 1, Time.Seconds));
        Db.SetDerived("a", "derived/session/a.jpg");
        Db.Execute("""
            INSERT INTO outbox(id,kind,payload,created_at,next_at)
            VALUES('u1','upload','{"path":"derived/session/a.jpg"}',1,1)
            """);
        Time.Seconds += 8 * 86400;
        Db.Purge(Root);
        Assert.True(File.Exists(PathOf("derived/session/a.jpg")));
        Db.Execute("UPDATE outbox SET sent_at=1 WHERE id='u1'");
        Db.Purge(Root);
        Assert.False(File.Exists(PathOf("derived/session/a.jpg")));
    }
}
