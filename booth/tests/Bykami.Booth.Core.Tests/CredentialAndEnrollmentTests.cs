using System.Text;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Xunit;

public class CredentialAndEnrollmentTests
{
    private const string ValidEnvelope = """
        {
          "booth_id": "bth_01",
          "token": "tok_secret_value",
          "outlet": {"id": "out_1", "code": "jajag", "timezone": "Asia/Jakarta"},
          "enrolled_at": "2027-01-10T08:00:00.1234567Z",
          "ignored": true
        }
        """;

    [Fact]
    public void ParsesSupervisorCredentialEnvelope()
    {
        byte[] bytes = Encoding.UTF8.GetBytes(ValidEnvelope);
        var credential = BoothCredential.Parse(bytes);
        Assert.Equal("bth_01", credential.BoothId);
        Assert.Equal("tok_secret_value", credential.Token);
        Assert.Equal("out_1", credential.Outlet.Id);
        Assert.Equal("jajag", credential.Outlet.Code);
        Assert.Equal("Asia/Jakarta", credential.Outlet.Timezone);
        Assert.Equal(new DateTimeOffset(2027, 1, 10, 8, 0, 0, TimeSpan.Zero).AddTicks(1234567), credential.EnrolledAt);
        Assert.True(BoothCredential.TryParse(bytes, out var parsed));
        Assert.Equal(credential, parsed);
        Assert.Equal(Path.Combine("/tmp/booth", "secrets", "credential.bin"), BoothCredential.PathFor("/tmp/booth"));
    }

    [Theory]
    [InlineData("")]
    [InlineData("not json")]
    [InlineData("{}")]
    [InlineData("""{"booth_id":"bth_01","token":"tok_secret_value","enrolled_at":"2027-01-10T08:00:00Z"}""")]
    [InlineData("""{"booth_id":"bth_01","token":"tok_secret_value","outlet":{"id":"out_1","code":"jajag"},"enrolled_at":"2027-01-10T08:00:00Z"}""")]
    [InlineData("""{"booth_id":" ","token":"tok_secret_value","outlet":{"id":"out_1","code":"jajag","timezone":"Asia/Jakarta"},"enrolled_at":"2027-01-10T08:00:00Z"}""")]
    [InlineData("""{"booth_id":"bth_01","token":"","outlet":{"id":"out_1","code":"jajag","timezone":"Asia/Jakarta"},"enrolled_at":"2027-01-10T08:00:00Z"}""")]
    [InlineData("""{"booth_id":"bth_01","token":"tok_secret_value","outlet":"x","enrolled_at":"2027-01-10T08:00:00Z"}""")]
    [InlineData("""{"booth_id":"bth_01","token":"tok_secret_value","outlet":{"id":"out_1","code":"jajag","timezone":"Asia/Jakarta"},"enrolled_at":"not-a-date"}""")]
    [InlineData("""{"booth_id":"bth_01","token":42,"outlet":{"id":"out_1","code":"jajag","timezone":"Asia/Jakarta"},"enrolled_at":"2027-01-10T08:00:00Z"}""")]
    public void InvalidCredentialIsRejectedWithoutExposingToken(string json)
    {
        byte[] bytes = Encoding.UTF8.GetBytes(json);
        Assert.False(BoothCredential.TryParse(bytes, out var parsed));
        Assert.Null(parsed);
        var error = Assert.Throws<InvalidDataException>(() => BoothCredential.Parse(bytes));
        Assert.DoesNotContain("tok_secret_value", error.Message);
    }

    [Theory]
    [InlineData("ABCDEFGH", "ABCDEFGH")]
    [InlineData("abcdefgh", "ABCDEFGH")]
    [InlineData("  abcd2345 \t", "ABCD2345")]
    [InlineData("23456789", null)]
    [InlineData("ABCDEFG1", null)]
    [InlineData("ABCDEFG0", null)]
    [InlineData("ABCDEFG", null)]
    [InlineData("ABCDEFGHI", null)]
    [InlineData("ABCD EFGH", null)]
    [InlineData("ABCDEFG-", null)]
    [InlineData("", null)]
    [InlineData("   ", null)]
    public void EnrollmentCodeNormalization(string input, string? expected)
    {
        Assert.Equal(expected, EnrollmentCode.Normalize(input));
        Assert.Equal(expected is not null, EnrollmentCode.TryNormalize(input, out string code));
        if (expected is not null) Assert.Equal(expected, code);
    }

    [Fact]
    public void EnrollmentCodeRejectsNullAndAllLettersAndDigitsOfAlphabetAreAccepted()
    {
        Assert.False(EnrollmentCode.TryNormalize(null, out _));
        foreach (char c in EnrollmentCode.Alphabet)
        {
            string code = new string(c, 8);
            Assert.True(EnrollmentCode.TryNormalize(code, out string normalized), code);
            Assert.Equal(code, normalized);
        }
        Assert.Equal(32, EnrollmentCode.Alphabet.Length);
        Assert.Equal(8, EnrollmentCode.Length);
    }

    [Fact]
    public void CloudRolePinsDisableEmptyRolesAndOverrideLocalBootstrap()
    {
        string techPin = "135790";
        string staffPin = "246801";
        string localTech = "111111";
        string localStaff = "222222";
        PinHash techHash = PinHash.Create(techPin);
        PinHash staffHash = PinHash.Create(staffPin);
        static string Encode(PinHash hash) =>
            $"pbkdf2-sha256${hash.Iterations}${Convert.ToBase64String(hash.Salt)}${Convert.ToBase64String(hash.Digest)}";
        string techEncoded = Encode(techHash);
        string staffEncoded = Encode(staffHash);

        Assert.Null(BoothPins.FromConfig(null));
        var both = BoothPins.FromConfig(BoothConfig.Parse($$"""
            {"technician_pin_hash":"{{techEncoded}}","staff_pin_hash":"{{staffEncoded}}"}
            """));
        Assert.NotNull(both);
        Assert.NotNull(both!.Technician);
        Assert.NotNull(both.Staff);
        var staffOnly = BoothPins.FromConfig(BoothConfig.Parse($$"""
            {"technician_pin_hash":"","staff_pin_hash":"{{staffEncoded}}"}
            """));
        Assert.NotNull(staffOnly);
        Assert.Null(staffOnly!.Technician);
        Assert.NotNull(staffOnly.Staff);
        var disabled = BoothPins.FromConfig(BoothConfig.Parse("""{"staff_pin_hash":"","technician_pin_hash":""}"""));
        Assert.NotNull(disabled);
        Assert.Null(disabled!.Technician);
        Assert.Null(disabled.Staff);
        var malformed = BoothPins.FromConfig(BoothConfig.Parse("""{"staff_pin_hash":"nope"}"""));
        Assert.NotNull(malformed);
        Assert.Null(malformed!.Staff);

        string root = Directory.CreateTempSubdirectory().FullName;
        try
        {
            var now = new DateTimeOffset(2027, 1, 10, 8, 0, 0, TimeSpan.Zero);
            var settings = new DeviceSettings
            {
                Local = new RolePins(PinHash.Create(localTech), PinHash.Create(localStaff))
            };
            settings.Save(root);
            Assert.Equal(Access.Technician, settings.Login(root, localTech, now));
            Assert.Equal(Access.Technician, settings.Login(root, techPin, now, both));
            Assert.Equal(Access.Staff, settings.Login(root, staffPin, now, both));
            Assert.Equal(Access.None, settings.Login(root, localTech, now, both));
            Assert.Equal(Access.Staff, settings.Login(root, staffPin, now, staffOnly));
            Assert.Equal(Access.None, settings.Login(root, techPin, now, staffOnly));
            Assert.Equal(Access.None, settings.Login(root, localTech, now, disabled));
            Assert.Equal(Access.None, settings.Login(root, staffPin, now, disabled));
        }
        finally
        {
            Directory.Delete(root, true);
        }
    }
}
