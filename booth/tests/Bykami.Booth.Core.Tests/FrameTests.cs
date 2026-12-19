using System.Text.Json;
using System.Security.Cryptography;

public class FrameTests : Fixture
{
    [Theory]
    [InlineData("a", true)]
    [InlineData("wisuda-2026", true)]
    [InlineData("", false)]
    [InlineData("../escape", false)]
    [InlineData("has/slash", false)]
    [InlineData("has\\backslash", false)]
    [InlineData("Has-Capitals", false)]
    [InlineData("has space", false)]
    [InlineData("has.dot", false)]
    public void SafeId(string id, bool safe)
    {
        Assert.Equal(safe, Frames.SafeId(id));
        Assert.False(Frames.SafeId(new string('a', 101)));
    }
    [Fact]
    public void CacheSwapAndWithdrawal()
    {
        string dir = PathOf("synced");
        byte[] bytes = [1, 2];
        string Manifest(params Frame[] frames) => JsonSerializer.Serialize(new FrameManifest(Time.GetUtcNow(), frames),
            new JsonSerializerOptions { PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower });
        Frame Make() => new("a", "Test", "4r", [new(1, 1, 20, 20)], Convert.ToHexStringLower(SHA256.HashData(bytes)));
        var f = Make();
        bool warned = false;
        Assert.True(Frames.Sync(dir, Manifest(f), _ => bytes, Time.GetUtcNow().AddHours(2), () => warned = true));
        Assert.True(warned);
        Assert.False(Frames.Sync(dir, Manifest(f), _ => throw new IOException(), Time.GetUtcNow()));
        Assert.Throws<InvalidDataException>(() => Frames.Parse(Manifest(f with { Id = "../a" })));
        Assert.Throws<InvalidDataException>(() => Frames.Parse(Manifest(f, f)));
        Assert.Throws<InvalidDataException>(() => Frames.Parse(Manifest(f with { Cells = [] })));
        bytes = [3];
        Assert.Throws<InvalidDataException>(() => Frames.Sync(dir, Manifest(Make()), _ => [4], Time.GetUtcNow()));
        Assert.Equal(new byte[] { 1, 2 }, File.ReadAllBytes(PathOf("synced/a/frame.png")));
        Assert.True(Frames.Sync(dir, Manifest(Make()), _ => bytes, Time.GetUtcNow()));
        Assert.Equal(bytes, File.ReadAllBytes(PathOf("synced/a/frame.png")));
        Assert.True(Frames.Sync(dir, Manifest(), _ => throw new IOException(), Time.GetUtcNow()));
        Assert.Empty(Directory.GetDirectories(dir));
        Assert.Equal("local", Frames.Merge([f], [Make()], [f with { Name = "local" }])["a"].Name);
    }
}
