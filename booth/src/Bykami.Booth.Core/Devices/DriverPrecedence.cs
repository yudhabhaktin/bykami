using Bykami.Booth.Core.Cloud;

namespace Bykami.Booth.Core.Devices;

/// <summary>
/// Pure binding precedence from FR-HAL 4: local technician override &gt; cloud
/// desired driver &gt; automatic when exactly one candidate is discovered &gt; none.
/// </summary>
public static class DriverPrecedence
{
    public static string RoleKey(DeviceRole role) => role switch
    {
        DeviceRole.Camera => "camera",
        DeviceRole.Trigger => "trigger",
        DeviceRole.Printer => "printer",
        DeviceRole.PaymentTerminal => "payment_terminal",
        DeviceRole.Scanner => "scanner",
        _ => throw new ArgumentOutOfRangeException(nameof(role), role, "Unknown device role.")
    };

    public static string? CloudDesired(DeviceRole role, BoothConfig? config) => config?.DesiredDriver(role);

    public static string? Select(DeviceRole role, BoothConfig? config, string? localOverride,
        IEnumerable<string>? discovered = null)
    {
        if (!string.IsNullOrWhiteSpace(localOverride)) return localOverride;
        if (CloudDesired(role, config) is { } desired) return desired;
        if (discovered is null) return null;
        string? only = null;
        foreach (var candidate in discovered)
        {
            if (string.IsNullOrWhiteSpace(candidate)) continue;
            if (only is null) only = candidate;
            else if (!string.Equals(only, candidate, StringComparison.Ordinal)) return null;
        }
        return only;
    }
}
