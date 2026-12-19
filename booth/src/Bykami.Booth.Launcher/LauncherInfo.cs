namespace Bykami.Booth.Launcher;

public static class LauncherInfo
{
    /// <summary>
    /// Stable stub version. Release packages are versioned by
    /// <c>booth/version.txt</c> plus the workflow run number; the Launcher
    /// identifies a build by its <c>launcher_sha256</c> in the manifest.
    /// </summary>
    public const string Version = "1.0.0";
}
