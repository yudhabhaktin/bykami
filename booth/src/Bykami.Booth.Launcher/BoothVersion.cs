namespace Bykami.Booth.Launcher;

internal static class BoothVersion
{
    public static bool TryParse(string? value, out string version)
    {
        version = "";
        if (string.IsNullOrWhiteSpace(value)) return false;
        string candidate = value.Trim();
        if (!Version.TryParse(candidate, out Version? parsed)) return false;
        if (parsed.Major < 0 || parsed.Minor < 0 || parsed.Build < 0 || parsed.Revision >= 0) return false;
        if (!string.Equals(parsed.ToString(), candidate, StringComparison.Ordinal)) return false;
        version = candidate;
        return true;
    }
}

internal static class CurrentVersion
{
    public static string Read(string root)
    {
        string path = LauncherLayout.CurrentVersionPath(root);
        if (!File.Exists(path))
            throw new InvalidDataException($"missing current version file: {path}");
        string text;
        try
        {
            text = File.ReadAllText(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            throw new InvalidDataException($"cannot read current version file {path}: {error.Message}", error);
        }
        if (!BoothVersion.TryParse(text, out string version))
            throw new InvalidDataException($"invalid current version in {path}: expected major.minor.patch");
        return version;
    }
}
