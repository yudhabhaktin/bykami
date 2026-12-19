using System.Security.Cryptography;
using System.Text.Json;
using System.Text.Json.Serialization;
using Bykami.Booth.Core.Cloud;
namespace Bykami.Booth.Core;

public sealed record ReleaseFile(string Name, long Size, string Sha256)
{
    public bool Matches(ReadOnlySpan<byte> bytes) => bytes.Length == Size && Convert.ToHexStringLower(SHA256.HashData(bytes)) == Sha256;
}
public sealed record Requirements(int WindowsBuildMin);
public sealed record Manifest(string Type, string Product, string Version, string Commit, DateTimeOffset CreatedAt,
    string MinSecureVersion, int HalVersion, Requirements Requires, ReleaseFile[] Files, string[] Migrations,
    string LauncherSha256,
    [property: JsonPropertyName("urgent")]
    [property: JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingDefault)]
    bool Urgent = false);

public enum UpdateAction { Skip, Defer, Install }
public sealed record Activity(bool? LiveSession, bool AppResponding, bool PrintPending, bool Capturing, TimeSpan Attract);

public static class Updates
{
    private static Version Parse(string value)
    {
        if (!Version.TryParse(value, out var v) || v.Build < 0 || v.Revision >= 0 || v.ToString() != value)
            throw new InvalidDataException("Expected major.minor.patch");
        return v;
    }
    private static bool Hash(string? value) => value is { Length: 64 } && value.All(char.IsAsciiHexDigitLower);

    public static Manifest Verify(byte[] bytes, string signature, ECDsa key, string desired)
    {
        byte[] sig = Convert.FromBase64String(signature);
        if (key.ExportParameters(false).Curve.Oid.Value != ECCurve.NamedCurves.nistP256.Oid.Value || sig.Length != 64 ||
            !key.VerifyData((byte[])[.. "bykami-booth-manifest-v1\n"u8, .. bytes], sig, HashAlgorithmName.SHA256,
                DSASignatureFormat.IeeeP1363FixedFieldConcatenation))
            throw new CryptographicException("Invalid booth release signature");

        var m = JsonSerializer.Deserialize<Manifest>(bytes, new JsonSerializerOptions
        {
            PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower,
            AllowDuplicateProperties = false,
            RespectRequiredConstructorParameters = true
        });
        if (m is not { Type: "release", Product: "bykami-booth", HalVersion: > 0, Requires.WindowsBuildMin: > 0, Files.Length: 1 }
            || m.Version != desired || Parse(m.MinSecureVersion) > Parse(desired) || m.CreatedAt == default ||
            string.IsNullOrWhiteSpace(m.Commit) || !Hash(m.LauncherSha256) || m.Migrations == null ||
            m.Files[0] is not { Size: > 0 } file || file.Name != $"bykami-booth-{desired}-win-x64.zip" || !Hash(file.Sha256))
            throw new InvalidDataException("Invalid booth release manifest");
        return m;
    }

    // badForGeneration is reset only when the server changes the desired generation.
    public static UpdateAction Plan(string current, string desired, string secureFloor, string minimum,
        TimeOnly outletTime, Activity activity, bool urgent = false, bool badForGeneration = false,
        UpdateWindow? window = null)
    {
        var target = Parse(desired);
        var installed = Parse(current);
        if (target == installed || target < Parse(secureFloor) || badForGeneration) return UpdateAction.Skip;
        // Unknown session status also blocks installation. A timeout never overrides this check.
        if (activity.LiveSession != false || activity.PrintPending || activity.Capturing ||
            (activity.AppResponding && activity.Attract < TimeSpan.FromSeconds(30))) return UpdateAction.Defer;
        bool inWindow = window is null
            ? outletTime.IsBetween(new(22, 30), new(9, 30))
            : window.Contains(outletTime);
        if (urgent || installed < Parse(minimum) || inWindow) return UpdateAction.Install;
        return UpdateAction.Defer;
    }

    public static bool IsCanonicalVersion(string? value)
    {
        if (string.IsNullOrWhiteSpace(value)) return false;
        try
        {
            Parse(value);
            return true;
        }
        catch (InvalidDataException)
        {
            return false;
        }
    }

    public static bool IsBelow(string left, string right) => Parse(left) < Parse(right);

    public static string MaxVersion(string left, string right) => Parse(left) >= Parse(right) ? left : right;
}
