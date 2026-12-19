using System.Security.Cryptography;
using System.Text.Json;

public class BoothPinsTests
{
    private static readonly string SaltToken = Convert.ToBase64String(new byte[16]);
    private static readonly string DigestToken = Convert.ToBase64String(new byte[32]);

    private static string Encoded(string iterations, string? salt = null, string? digest = null) =>
        $"pbkdf2-sha256${iterations}${salt ?? SaltToken}${digest ?? DigestToken}";

    private static string GeneratedVector(string pin, int iterations, out byte[] salt, out byte[] digest)
    {
        salt = Enumerable.Range(1, 16).Select(value => (byte)value).ToArray();
        digest = Rfc2898DeriveBytes.Pbkdf2(pin, salt, iterations, HashAlgorithmName.SHA256, 32);
        return $"pbkdf2-sha256${iterations}${Convert.ToBase64String(salt)}${Convert.ToBase64String(digest)}";
    }

    [Fact]
    public void VerifiesGeneratedCloudVectorWithParsedIterations()
    {
        string encoded = GeneratedVector("123456", 600001, out var salt, out var digest);
        Assert.True(BoothPins.Verify(encoded, "123456"));
        Assert.False(BoothPins.Verify(encoded, "123450"));
        Assert.False(BoothPins.Verify(encoded, ""));
        Assert.True(PinHash.TryParse(encoded, out var parsed));
        Assert.NotNull(parsed);
        Assert.Equal(600001, parsed!.Iterations);
        Assert.Equal(salt, parsed.Salt);
        Assert.Equal(digest, parsed.Digest);
        Assert.Equal(600000, PinHash.DefaultIterations);
        Assert.Equal(600000, PinHash.Create("123456").Iterations);
    }

    [Fact]
    public void EmptyHashDisablesCloudPin()
    {
        string encoded = GeneratedVector("123456", 600000, out _, out _);
        Assert.False(BoothPins.Verify(null, "123456"));
        Assert.False(BoothPins.Verify("", "123456"));
        Assert.False(BoothPins.Verify("   ", "123456"));
        Assert.False(BoothPins.Verify(encoded, null));
        Assert.False(BoothPins.Verify(encoded, ""));
    }

    [Theory]
    [InlineData("600000", true)]
    [InlineData("600001", true)]
    [InlineData("999999", true)]
    [InlineData("1000000", true)]
    [InlineData("9999999", true)]
    [InlineData("599999", false)]
    [InlineData("59999", false)]
    [InlineData("0", false)]
    [InlineData("10000000", false)]
    [InlineData("99999999", false)]
    [InlineData("0600000", false)]
    [InlineData("60000a", false)]
    [InlineData("-600000", false)]
    [InlineData("+600000", false)]
    [InlineData("600000.0", false)]
    [InlineData("", false)]
    public void IterationBoundsAreEnforcedWithoutRunningTheKdf(string iterations, bool accepted)
    {
        string encoded = Encoded(iterations);
        Assert.Equal(accepted, PinHash.TryParse(encoded, out var parsed));
        Assert.Equal(accepted, parsed is not null);
        if (!accepted) Assert.False(BoothPins.Verify(encoded, "123456"));
    }

    [Fact]
    public void MalformedHashesReturnFalseWithoutThrowing()
    {
        string[] malformed =
        [
            "pbkdf2-sha1$600000$" + SaltToken + "$" + DigestToken,
            "PBKDF2-SHA256$600000$" + SaltToken + "$" + DigestToken,
            "pbkdf2-sha256$600000$" + SaltToken,
            Encoded("600000") + "$extra",
            "pbkdf2-sha256$600000$$" + DigestToken,
            "pbkdf2-sha256$600000$" + SaltToken + "$",
            Encoded("600000", salt: "c2FsdA=="),
            Encoded("600000", salt: "c2FsdHNhbHRzYWx0c2FsdA="),
            Encoded("600000", salt: "c2FsdHNhbHRzYWx0c2FsdA== "),
            Encoded("600000", salt: "!!!!!!!!!!!!!!!!"),
            Encoded("600000", digest: "c2FsdA=="),
            Encoded("600000", digest: Convert.ToBase64String(new byte[16])),
            Encoded("600000", digest: "############################################"),
            " pbkdf2-sha256$600000$" + SaltToken + "$" + DigestToken
        ];
        foreach (var hash in malformed)
        {
            Assert.False(PinHash.TryParse(hash, out var parsed), hash);
            Assert.Null(parsed);
            Assert.False(BoothPins.Verify(hash, "123456"), hash);
        }
        Assert.False(BoothPins.TryParse(null, out _));
    }

    [Fact]
    public void OldDeviceSettingsPinHashDefaultsToStage3Iterations()
    {
        var created = PinHash.Create("123456");
        string json = JsonSerializer.Serialize(new { Salt = created.Salt, Digest = created.Digest });
        var loaded = JsonSerializer.Deserialize<PinHash>(json)!;
        Assert.Equal(600000, loaded.Iterations);
        Assert.Equal(created.Salt, loaded.Salt);
        Assert.Equal(created.Digest, loaded.Digest);
    }
}
