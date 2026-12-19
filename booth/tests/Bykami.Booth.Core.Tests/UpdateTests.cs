using System.Security.Cryptography;
using System.Text.Json;

public class UpdateTests : Domain
{
    private static readonly Activity Idle = new(false, true, false, false, TimeSpan.FromSeconds(30));
    [Theory]
    [InlineData(true, true)]
    [InlineData(true, false)]
    [InlineData(false, true)]
    [InlineData(false, false)]
    public void EvenPastTheOldBoundNeverInstallUntilSessionEnds(bool urgent, bool responding)
    {
        var id = Start(false);
        UpdateAction Poll() => Updates.Plan("1.0.1", "1.0.2", "1.0.0", "1.0.0", new(23, 0),
            Idle with { LiveSession = Db.Live != null, AppResponding = responding }, urgent);
        Time.Seconds += 86400;
        Assert.Equal(UpdateAction.Defer, Poll());
        Db.MarkPaid(id);
        Time.Seconds += 86400;
        Assert.Equal(UpdateAction.Defer, Poll());
        Db.Close(id);
        Assert.Equal(UpdateAction.Install, Poll());
    }
    [Fact]
    public void FloorsWindowAndIdle()
    {
        UpdateAction Poll(Activity a, string target = "1.0.10", int hour = 22, int minute = 30, bool urgent = false, string min = "1.0.0", bool bad = false)
            => Updates.Plan("1.0.9", target, "1.0.5", min, new(hour, minute), a, urgent, bad);
        Assert.Equal(UpdateAction.Skip, Poll(Idle, "1.0.9"));
        Assert.Equal(UpdateAction.Skip, Poll(Idle, "1.0.4", urgent: true));
        Assert.Equal(UpdateAction.Skip, Poll(Idle, bad: true));
        Assert.Equal(UpdateAction.Install, Poll(Idle, "1.0.5"));
        Assert.Equal(UpdateAction.Install, Poll(Idle, hour: 9, minute: 29));
        Assert.Equal(UpdateAction.Defer, Poll(Idle, hour: 9));
        Assert.Equal(UpdateAction.Defer, Poll(Idle, minute: 29));
        Assert.Equal(UpdateAction.Install, Poll(Idle, hour: 12, urgent: true));
        Assert.Equal(UpdateAction.Install, Poll(Idle, hour: 12, min: "1.0.10"));
        Assert.Equal(UpdateAction.Defer, Poll(Idle with { LiveSession = null, AppResponding = false }));
        Assert.Equal(UpdateAction.Defer, Poll(Idle with { Capturing = true }));
        Assert.Equal(UpdateAction.Defer, Poll(Idle with { PrintPending = true }));
        Assert.Equal(UpdateAction.Defer, Poll(Idle with { Attract = TimeSpan.Zero }));
        Assert.Throws<InvalidDataException>(() => Poll(Idle, "1.0"));
    }

    [Fact]
    public void SignedBytesAndAsset()
    {
        using var key = ECDsa.Create(ECCurve.NamedCurves.nistP256);
        using var other = ECDsa.Create(ECCurve.NamedCurves.nistP256);
        byte[] zip = [1, 2];
        string sum = Convert.ToHexStringLower(SHA256.HashData(zip));
        Manifest manifest = new("release", "bykami-booth", "1.4.28", "abc", Time.GetUtcNow(), "1.4.20", 1, new(22621),
            [new("bykami-booth-1.4.28-win-x64.zip", 2, sum)], ["1001_spool_job.sql"], sum);
        byte[] Encode(Manifest m) => JsonSerializer.SerializeToUtf8Bytes(m, new JsonSerializerOptions { PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower });
        string Sign(byte[] data) => Convert.ToBase64String(key.SignData((byte[])[.. "bykami-booth-manifest-v1\n"u8, .. data], HashAlgorithmName.SHA256,
            DSASignatureFormat.IeeeP1363FixedFieldConcatenation));
        var bytes = Encode(manifest);
        var sig = Sign(bytes);
        var verified = Updates.Verify(bytes, sig, key, "1.4.28");
        Assert.True(verified.Files[0].Matches(zip));
        Assert.False(verified.Files[0].Matches([1, 3]));
        Assert.Throws<CryptographicException>(() => Updates.Verify([.. bytes, 32], sig, key, "1.4.28"));
        Assert.Throws<CryptographicException>(() => Updates.Verify(bytes, sig, other, "1.4.28"));
        Assert.Throws<InvalidDataException>(() => Updates.Verify(bytes, sig, key, "1.4.29"));
        foreach (var bad in new[] { manifest with { MinSecureVersion = "1.5.0" }, manifest with { Product = "agent" }, manifest with { Type = "vendor" } })
        {
            var data = Encode(bad);
            Assert.Throws<InvalidDataException>(() => Updates.Verify(data, Sign(data), key, "1.4.28"));
        }
    }
}
