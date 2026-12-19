namespace Bykami.Booth.Core.Cloud;

/// <summary>
/// Enrollment codes are eight characters from Go's <c>crypto/rand.Text()</c>
/// alphabet (RFC 4648 base32 without padding): A-Z and 2-7. Normalization
/// trims surrounding whitespace and uppercases; invalid input is rejected.
/// </summary>
public static class EnrollmentCode
{
    public const int Length = 8;
    public const string Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

    public static bool TryNormalize(string? input, out string code)
    {
        code = "";
        if (string.IsNullOrWhiteSpace(input)) return false;
        string normalized = input.Trim().ToUpperInvariant();
        if (normalized.Length != Length) return false;
        foreach (char c in normalized)
        {
            if (!((c >= 'A' && c <= 'Z') || (c >= '2' && c <= '7'))) return false;
        }
        code = normalized;
        return true;
    }

    public static string? Normalize(string? input) => TryNormalize(input, out string code) ? code : null;
}
