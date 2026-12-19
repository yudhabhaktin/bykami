using System.Diagnostics;

namespace Bykami.Booth.Launcher;

internal static class LauncherRunner
{
    public static int Run(string root, IReadOnlyList<string> forwardedArgs)
    {
        string version = CurrentVersion.Read(root);
        string appPath = LauncherLayout.AppExecutablePath(root, version);
        if (!File.Exists(appPath))
            throw new FileNotFoundException($"App executable not found for version {version}: {appPath}", appPath);
        var startInfo = new ProcessStartInfo
        {
            FileName = appPath,
            UseShellExecute = false,
            WorkingDirectory = Path.GetDirectoryName(appPath)!
        };
        string marker = Path.Combine(root, "state", "data-root");
        if (!forwardedArgs.Contains("--root") && File.Exists(marker))
        {
            startInfo.ArgumentList.Add("--root");
            startInfo.ArgumentList.Add(File.ReadAllText(marker).Trim());
        }
        foreach (string arg in forwardedArgs) startInfo.ArgumentList.Add(arg);
        using Process process = Process.Start(startInfo)
            ?? throw new InvalidOperationException($"could not start App: {appPath}");
        process.WaitForExit();
        return process.ExitCode;
    }
}
