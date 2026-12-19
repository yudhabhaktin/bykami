using Bykami.Booth.Core.Cloud;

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

    /// <summary>
    /// Builds the cloud RolePins from an applied config snapshot. A null config
    /// returns null so callers fall back to the local bootstrap PINs. An applied
    /// config always returns RolePins; an empty or malformed hash leaves that
    /// role disabled (null).
    /// </summary>
    public static RolePins? FromConfig(BoothConfig? config)
    {
        if (config is null) return null;
        TryParse(config.TechnicianPinHash, out var technician);
        TryParse(config.StaffPinHash, out var staff);
        return new RolePins(technician, staff);
    }
}
