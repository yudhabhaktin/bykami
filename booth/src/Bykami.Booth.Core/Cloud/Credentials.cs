using System.Globalization;
using System.Text.Json;

namespace Bykami.Booth.Core.Cloud;

public sealed record CredentialOutlet(string Id, string Code, string Timezone);

/// <summary>
/// The DPAPI-protected credential envelope written by the Supervisor to
/// <c>&lt;root&gt;/secrets/credential.bin</c>. This type covers the JSON
/// envelope only; the platform DPAPI unprotect layer lives in the App.
/// </summary>
public sealed record BoothCredential(
    string BoothId,
    string Token,
    CredentialOutlet Outlet,
    DateTimeOffset EnrolledAt)
{
    public static string PathFor(string root) => Path.Combine(root, "secrets", "credential.bin");

    public static BoothCredential Parse(ReadOnlySpan<byte> plaintext)
    {
        if (plaintext.IsEmpty) throw new InvalidDataException("Credential file is empty.");
        try
        {
            using var document = JsonDocument.Parse(plaintext.ToArray());
            var root = document.RootElement;
            if (root.ValueKind != JsonValueKind.Object)
                throw new InvalidDataException("Invalid credential file.");
            if (!TryString(root, "booth_id", out string boothId) ||
                !TryString(root, "token", out string token) ||
                !root.TryGetProperty("outlet", out var outlet) ||
                outlet.ValueKind != JsonValueKind.Object ||
                !TryString(outlet, "id", out string outletId) ||
                !TryString(outlet, "code", out string outletCode) ||
                !TryString(outlet, "timezone", out string timezone))
                throw new InvalidDataException("Credential file is missing required fields.");
            if (!TryString(root, "enrolled_at", out string enrolledText) ||
                !DateTimeOffset.TryParse(enrolledText, CultureInfo.InvariantCulture,
                    DateTimeStyles.RoundtripKind, out var enrolledAt))
                throw new InvalidDataException("Credential file has an invalid enrolled_at.");
            return new BoothCredential(boothId, token,
                new CredentialOutlet(outletId, outletCode, timezone), enrolledAt);
        }
        catch (JsonException)
        {
            throw new InvalidDataException("Invalid credential file.");
        }
    }

    public static bool TryParse(ReadOnlySpan<byte> plaintext, out BoothCredential? credential)
    {
        try
        {
            credential = Parse(plaintext);
            return true;
        }
        catch (Exception error) when (error is InvalidDataException or IOException or ArgumentException)
        {
            credential = null;
            return false;
        }
    }

    private static bool TryString(JsonElement element, string name, out string value)
    {
        value = "";
        if (!element.TryGetProperty(name, out var property) || property.ValueKind != JsonValueKind.String)
            return false;
        string? text = property.GetString();
        if (string.IsNullOrWhiteSpace(text)) return false;
        value = text;
        return true;
    }
}
