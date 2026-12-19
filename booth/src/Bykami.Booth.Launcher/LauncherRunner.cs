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
        foreach (string arg in forwardedArgs)
        {
            if (arg == "--kiosk" && OperatingSystem.IsWindows())
            {
                // Assigned Access starts us in the kiosk profile. HKCU during setup
                // would instead change the technician's notification preferences.
                const string settings = @"HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion";
                Microsoft.Win32.Registry.SetValue(settings + @"\PushNotifications", "ToastEnabled", 0);
                Microsoft.Win32.Registry.SetValue(settings + @"\ContentDeliveryManager", "SoftLandingEnabled", 0);
                Microsoft.Win32.Registry.SetValue(@"HKEY_CURRENT_USER\Software\Microsoft\TabletTip\1.7",
                    "EnableDesktopModeAutoInvoke", 0);
            }
            else startInfo.ArgumentList.Add(arg);
        }
        using Process process = Process.Start(startInfo)
            ?? throw new InvalidOperationException($"could not start App: {appPath}");
        process.WaitForExit();
        return process.ExitCode;
    }
}
