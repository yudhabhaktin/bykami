using System.Diagnostics;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using Bykami.Booth.Core.Cloud;

namespace Bykami.Booth.Supervisor;

public static class SupervisorInfo
{
    public static string GetSupervisorVersion()
    {
        var assembly = typeof(SupervisorInfo).Assembly;
        string? informational = assembly.GetCustomAttribute<AssemblyInformationalVersionAttribute>()?.InformationalVersion;
        if (!string.IsNullOrWhiteSpace(informational))
        {
            int plus = informational.IndexOf('+');
            if (plus > 0) informational = informational[..plus];
            if (!string.IsNullOrWhiteSpace(informational)) return informational;
        }
        Version? version = assembly.GetName().Version;
        return version is null ? "0.0.0" : $"{version.Major}.{version.Minor}.{Math.Max(0, version.Build)}";
    }

    public static string WindowsBuild()
        => Environment.OSVersion.Version.ToString();

    public static long DiskFreeGb(string root)
    {
        try
        {
            string full = Path.GetFullPath(root);
            string? driveRoot = Path.GetPathRoot(full);
            if (string.IsNullOrEmpty(driveRoot)) return 0;
            return new DriveInfo(driveRoot).AvailableFreeSpace / (1024L * 1024 * 1024);
        }
        catch (Exception error) when (error is IOException or ArgumentException or UnauthorizedAccessException)
        {
            return 0;
        }
    }

    public static string Fingerprint()
    {
        string material;
        try
        {
            object? guid = OperatingSystem.IsWindows()
                ? Microsoft.Win32.Registry.GetValue(
                    @"HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Cryptography", "MachineGuid", null)
                : null;
            material = guid is string text && !string.IsNullOrWhiteSpace(text)
                ? "machine-guid:" + text
                : $"machine:{Environment.MachineName}|{RuntimeInformation.OSDescription}|{RuntimeInformation.OSArchitecture}";
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or System.Security.SecurityException)
        {
            material = $"machine:{Environment.MachineName}|{RuntimeInformation.OSDescription}|{RuntimeInformation.OSArchitecture}";
        }
        return Convert.ToHexStringLower(SHA256.HashData(Encoding.UTF8.GetBytes(material)));
    }

    public static MachineInfo Machine(SupervisorOptions options) => new(
        (options.MachineNameProvider ?? (() => Environment.MachineName))(),
        (options.WindowsBuildProvider ?? WindowsBuild)(),
        (options.FingerprintProvider ?? Fingerprint)());

    public static long DiskFreeGb(SupervisorOptions options)
        => options.DiskFreeGbProvider?.Invoke() ?? DiskFreeGb(options.Root);

    public static bool TryKillProcess(int pid, out string error)
    {
        error = "";
        try
        {
            using var process = Process.GetProcessById(pid);
            if (process.HasExited) return false;
            process.Kill(entireProcessTree: true);
            process.WaitForExit(2000);
            return true;
        }
        catch (ArgumentException)
        {
            error = "process not found";
            return false;
        }
        catch (Exception error2) when (error2 is InvalidOperationException or System.ComponentModel.Win32Exception or NotSupportedException)
        {
            error = error2.Message;
            return false;
        }
    }

    public static bool IsVersionBelow(string current, string? minimum)
    {
        ParsedVersion? installed = ParseVersion(current);
        ParsedVersion? floor = ParseVersion(minimum);
        if (installed is null || floor is null) return false;
        for (int i = 0; i < 4; i++)
        {
            if (installed.Core[i] != floor.Core[i]) return installed.Core[i] < floor.Core[i];
        }
        if (installed.Prerelease is null) return false;
        if (floor.Prerelease is null) return true;
        return ComparePrerelease(installed.Prerelease, floor.Prerelease) < 0;
    }

    private sealed record ParsedVersion(int[] Core, string? Prerelease);

    private static ParsedVersion? ParseVersion(string? value)
    {
        if (string.IsNullOrWhiteSpace(value)) return null;
        string text = value.Trim();
        if (text.StartsWith('v') || text.StartsWith('V')) text = text[1..];
        int plus = text.IndexOf('+');
        if (plus >= 0) text = text[..plus];
        string? prerelease = null;
        int dash = text.IndexOf('-');
        if (dash >= 0)
        {
            prerelease = text[(dash + 1)..];
            text = text[..dash];
        }
        string[] segments = text.Split('.');
        if (segments.Length is 0 or > 4) return null;
        var core = new int[4];
        for (int i = 0; i < segments.Length; i++)
        {
            if (!int.TryParse(segments[i], System.Globalization.NumberStyles.None,
                    System.Globalization.CultureInfo.InvariantCulture, out int part) || part < 0)
                return null;
            core[i] = part;
        }
        return new ParsedVersion(core, string.IsNullOrEmpty(prerelease) ? null : prerelease);
    }

    private static int ComparePrerelease(string left, string right)
    {
        string[] a = left.Split('.');
        string[] b = right.Split('.');
        for (int i = 0; i < Math.Max(a.Length, b.Length); i++)
        {
            if (i >= a.Length) return -1;
            if (i >= b.Length) return 1;
            bool aNumber = int.TryParse(a[i], System.Globalization.NumberStyles.None,
                System.Globalization.CultureInfo.InvariantCulture, out int aValue);
            bool bNumber = int.TryParse(b[i], System.Globalization.NumberStyles.None,
                System.Globalization.CultureInfo.InvariantCulture, out int bValue);
            int compared = aNumber && bNumber ? aValue.CompareTo(bValue)
                : aNumber ? -1
                : bNumber ? 1
                : string.CompareOrdinal(a[i], b[i]);
            if (compared != 0) return compared;
        }
        return 0;
    }
}
