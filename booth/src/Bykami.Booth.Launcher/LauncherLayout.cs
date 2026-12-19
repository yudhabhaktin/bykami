namespace Bykami.Booth.Launcher;

internal static class LauncherLayout
{
    public const string ServiceName = "BykamiBooth";

    public static string ResolveDefaultRoot(string baseDirectory)
    {
        string directory = Path.TrimEndingDirectorySeparator(Path.GetFullPath(baseDirectory));
        // Installed layout (plan section 8.8): the Launcher sits at the Booth
        // root, so its directory is the root. When run from the published zip
        // staging folder `launcher/`, the parent holding state/ or versions/
        // is the root.
        if (HasBoothDirectories(directory)) return directory;
        if (Path.GetDirectoryName(directory) is { Length: > 0 } parent && HasBoothDirectories(parent))
            return parent;
        return directory;
    }

    private static bool HasBoothDirectories(string directory)
        => Directory.Exists(Path.Combine(directory, "state")) ||
           Directory.Exists(Path.Combine(directory, "versions"));

    public static string CurrentVersionPath(string root) => Path.Combine(root, "state", "current-version");

    public static string UpdateStatePath(string root) => Path.Combine(root, "state", "update.json");

    public static string AppExecutablePath(string root, string version)
        => Path.Combine(root, "versions", version, "app", "Bykami.Booth.App.exe");

    public static string SupervisorExecutablePath(string root, string version)
        => Path.Combine(root, "versions", version, "supervisor", "Bykami.Booth.Supervisor.exe");
}
