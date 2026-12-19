namespace Bykami.Booth.Core;

/// <summary>Cloud staff/technician PIN verification.</summary>
public static class BoothPins
{
    /// <summary>
    /// Verifies a PIN against a cloud hash. An absent or empty hash disables the
    /// corresponding cloud PIN and always returns false; malformed hashes also
    /// return false without throwing.
    /// </summary>
    public static bool Verify(string? hash, string? pin)
    {
        if (string.IsNullOrWhiteSpace(hash) || string.IsNullOrEmpty(pin)) return false;
        return PinHash.TryParse(hash, out var parsed) && parsed!.Matches(pin);
    }

    public static bool TryParse(string? hash, out PinHash? parsed) => PinHash.TryParse(hash, out parsed);
}
