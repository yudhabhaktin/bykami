namespace Bykami.Booth.Launcher;

internal static class LauncherSelfTest
{
    public static void Run()
    {
        string temp = Path.Combine(Path.GetTempPath(), "bykami-launcher-selftest-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(temp);
        try
        {
            if (!BoothVersion.TryParse(LauncherInfo.Version, out _))
                throw new InvalidDataException($"launcher version is not major.minor.patch: {LauncherInfo.Version}");

            string root = Path.Combine(temp, "Booth");
            Directory.CreateDirectory(Path.Combine(root, "state"));
            string pointerPath = LauncherLayout.CurrentVersionPath(root);
            AtomicFile.WriteAllText(pointerPath, "1.2.3\n");
            if (CurrentVersion.Read(root) != "1.2.3")
                throw new InvalidDataException("current-version read did not trim/parse the pointer");
            string appPath = LauncherLayout.AppExecutablePath(root, "1.2.3");
            Directory.CreateDirectory(Path.GetDirectoryName(appPath)!);
            File.WriteAllBytes(appPath, []);
            if (!File.Exists(appPath)) throw new InvalidDataException("App path did not resolve");

            AtomicFile.WriteAllText(pointerPath, "1.2");
            ExpectFailure(() => CurrentVersion.Read(root), "incomplete current-version");
            AtomicFile.WriteAllText(pointerPath, "1.02.3");
            ExpectFailure(() => CurrentVersion.Read(root), "non-canonical current-version");
            File.Delete(pointerPath);
            ExpectFailure(() => CurrentVersion.Read(root), "missing current-version");

            string updateState = LauncherLayout.UpdateStatePath(root);
            AtomicFile.WriteAllText(updateState,
                """{"current":"1.2.3","previous":"1.2.2","pending":null,"attempts":0,"bad":[],"floor":"1.0.0","stage":"swapping"}""");
            string supervisorPath = LauncherLayout.SupervisorExecutablePath(root, "1.2.2");
            Directory.CreateDirectory(Path.GetDirectoryName(supervisorPath)!);
            File.WriteAllBytes(supervisorPath, []);
            RollbackPlan plan = LauncherRollback.Prepare(root);
            if (plan.PreviousVersion != "1.2.2" || plan.ServiceBinaryPath != supervisorPath ||
                plan.PointerPath != pointerPath)
                throw new InvalidDataException("rollback plan did not resolve the previous version");
            string? configuredService = null;
            LauncherRollback.Execute(plan, AtomicFile.WriteAllText, binaryPath => configuredService = binaryPath);
            if (CurrentVersion.Read(root) != "1.2.2" || configuredService != supervisorPath)
                throw new InvalidDataException("rollback execution did not write the pointer and service path");
            AtomicFile.WriteAllText(updateState, """{"previous":"not-a-version"}""");
            ExpectFailure(() => LauncherRollback.Prepare(root), "invalid previous version");

            LauncherInvocation invocation = LauncherCommand.Parse(["--booth-root", root], temp);
            if (invocation.Mode != LauncherMode.Run || invocation.Root != Path.GetFullPath(root) ||
                invocation.ForwardedArgs.Length != 0)
                throw new InvalidDataException("booth-root resolution failed");
            LauncherInvocation forwarded = LauncherCommand.Parse(
                ["--booth-root", root, "--root", Path.Combine(temp, "data"), "--dev"], temp);
            if (forwarded.ForwardedArgs.Length != 3 || forwarded.ForwardedArgs[0] != "--root" ||
                forwarded.ForwardedArgs[2] != "--dev")
                throw new InvalidDataException("argument forwarding failed");
        }
        finally
        {
            try
            {
                Directory.Delete(temp, recursive: true);
            }
            catch (IOException)
            {
            }
            catch (UnauthorizedAccessException)
            {
            }
        }
    }

    private static void ExpectFailure(Action action, string description)
    {
        try
        {
            action();
        }
        catch (Exception error) when (error is InvalidDataException or PlatformNotSupportedException)
        {
            return;
        }
        throw new InvalidDataException($"self-test expected failure for {description}");
    }
}
