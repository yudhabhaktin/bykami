using Bykami.Booth;
using Bykami.Booth.Launcher;
using Xunit;

namespace Bykami.Booth.Launcher.Tests;

public sealed class LauncherCommandTests
{
    [Fact]
    public void DefaultRootIsInstalledDirectoryOrStagedParent()
    {
        using var temp = new TempDirectory();
        string installed = Path.Combine(temp.Root, "Booth");
        Directory.CreateDirectory(installed);
        Assert.Equal(installed, LauncherLayout.ResolveDefaultRoot(installed));

        string stage = Path.Combine(temp.Root, "stage");
        string stagedLauncher = Path.Combine(stage, "launcher");
        Directory.CreateDirectory(stagedLauncher);
        Assert.Equal(stagedLauncher, LauncherLayout.ResolveDefaultRoot(stagedLauncher));
        Directory.CreateDirectory(Path.Combine(stage, "state"));
        Assert.Equal(stage, LauncherLayout.ResolveDefaultRoot(stagedLauncher));

        string orphan = Path.Combine(temp.Root, "orphan", "launcher");
        Directory.CreateDirectory(orphan);
        Assert.Equal(orphan, LauncherLayout.ResolveDefaultRoot(orphan));
    }

    [Fact]
    public void ParsesRootOverrideModesAndForwardedArguments()
    {
        using var temp = new TempDirectory();
        string root = Path.Combine(temp.Root, "booth-root");
        LauncherInvocation run = LauncherCommand.Parse(
            ["--booth-root", root, "--root", "data", "--dev", "value with space"], temp.Root);
        Assert.Equal(LauncherMode.Run, run.Mode);
        Assert.True(run.RootFromArgument);
        Assert.Equal(Path.GetFullPath(root), run.Root);
        Assert.Equal(new[] { "--root", "data", "--dev", "value with space" }, run.ForwardedArgs);

        LauncherInvocation inline = LauncherCommand.Parse(
            ["--booth-root=" + root, "--pipe-name", "booth-test"], temp.Root);
        Assert.Equal(LauncherMode.Run, inline.Mode);
        Assert.Equal(Path.GetFullPath(root), inline.Root);
        Assert.Equal(new[] { "--pipe-name", "booth-test" }, inline.ForwardedArgs);

        LauncherInvocation selfTest = LauncherCommand.Parse(["--self-test", "--booth-root", root], temp.Root);
        Assert.Equal(LauncherMode.SelfTest, selfTest.Mode);
        Assert.Equal(Path.GetFullPath(root), selfTest.Root);
        Assert.Empty(selfTest.ForwardedArgs);

        LauncherInvocation rollback = LauncherCommand.Parse(["--rollback"], temp.Root);
        Assert.Equal(LauncherMode.Rollback, rollback.Mode);
        Assert.False(rollback.RootFromArgument);
        Assert.Equal(Path.TrimEndingDirectorySeparator(Path.GetFullPath(temp.Root)), rollback.Root);

        LauncherInvocation version = LauncherCommand.Parse(["--version"], temp.Root);
        Assert.Equal(LauncherMode.Version, version.Mode);
    }

    [Fact]
    public void RejectsMissingRootValueAndConflictingModes()
    {
        using var temp = new TempDirectory();
        Assert.Throws<ArgumentException>(() => LauncherCommand.Parse(["--booth-root"], temp.Root));
        Assert.Throws<ArgumentException>(() => LauncherCommand.Parse(["--booth-root", " "], temp.Root));
        Assert.Throws<ArgumentException>(() => LauncherCommand.Parse(["--booth-root="], temp.Root));
        Assert.Throws<ArgumentException>(() => LauncherCommand.Parse(["--rollback", "--self-test"], temp.Root));
        Assert.Throws<ArgumentException>(() => LauncherCommand.Parse(["--version", "--rollback"], temp.Root));
    }

    [Fact]
    public void ReleaseKeyPlaceholderIsEmptyOrSpkiPem()
    {
        string pem = ReleaseKeys.ReleasePublicKeyPem;
        Assert.NotNull(pem);
        Assert.True(pem.Length == 0 || pem.Contains("BEGIN PUBLIC KEY", StringComparison.Ordinal));
    }
}

public sealed class VersionPointerTests
{
    [Theory]
    [InlineData("0.0.1", "0.0.1")]
    [InlineData("1.2.3", "1.2.3")]
    [InlineData("10.20.30", "10.20.30")]
    [InlineData(" 1.4.28 \r\n", "1.4.28")]
    public void TryParseAcceptsCanonicalThreePartVersions(string input, string expected)
    {
        Assert.True(BoothVersion.TryParse(input, out string parsed));
        Assert.Equal(expected, parsed);
    }

    [Theory]
    [InlineData(null)]
    [InlineData("")]
    [InlineData("   ")]
    [InlineData("1")]
    [InlineData("1.2")]
    [InlineData("1.2.3.4")]
    [InlineData("1.2.3.0")]
    [InlineData("01.2.3")]
    [InlineData("1.02.3")]
    [InlineData("1.2.03")]
    [InlineData("v1.2.3")]
    [InlineData("1.2.3-rc1")]
    [InlineData("1.2.3+meta")]
    [InlineData("a.b.c")]
    [InlineData("1..2")]
    [InlineData("999999999999999999999.1.1")]
    [InlineData("1.2.3/../../outside")]
    public void TryParseRejectsInvalidOrNonCanonicalVersions(string? input)
    {
        Assert.False(BoothVersion.TryParse(input, out string parsed));
        Assert.Equal("", parsed);
    }

    [Fact]
    public void ReadsCurrentVersionWithTrimAndBom()
    {
        using var temp = new TempDirectory();
        string state = Path.Combine(temp.Root, "state");
        Directory.CreateDirectory(state);
        string pointer = Path.Combine(state, "current-version");
        File.WriteAllText(pointer, "1.4.28\n");
        Assert.Equal("1.4.28", CurrentVersion.Read(temp.Root));
        File.WriteAllText(pointer, "1.5.1", new System.Text.UTF8Encoding(true));
        Assert.Equal("1.5.1", CurrentVersion.Read(temp.Root));
    }

    [Fact]
    public void RejectsMissingOrInvalidCurrentVersion()
    {
        using var temp = new TempDirectory();
        InvalidDataException missing = Assert.Throws<InvalidDataException>(() => CurrentVersion.Read(temp.Root));
        Assert.Contains("missing current version", missing.Message, StringComparison.Ordinal);
        Directory.CreateDirectory(Path.Combine(temp.Root, "state"));
        string pointer = Path.Combine(temp.Root, "state", "current-version");
        File.WriteAllText(pointer, "1.4");
        InvalidDataException invalid = Assert.Throws<InvalidDataException>(() => CurrentVersion.Read(temp.Root));
        Assert.Contains("major.minor.patch", invalid.Message, StringComparison.Ordinal);
    }

    [Fact]
    public void ResolvesVersionedAppAndSupervisorPaths()
    {
        string root = Path.Combine(Path.GetTempPath(), "booth");
        Assert.Equal(Path.Combine(root, "state", "current-version"), LauncherLayout.CurrentVersionPath(root));
        Assert.Equal(Path.Combine(root, "state", "update.json"), LauncherLayout.UpdateStatePath(root));
        Assert.Equal(Path.Combine(root, "versions", "1.2.3", "app", "Bykami.Booth.App.exe"),
            LauncherLayout.AppExecutablePath(root, "1.2.3"));
        Assert.Equal(Path.Combine(root, "versions", "1.2.2", "supervisor", "Bykami.Booth.Supervisor.exe"),
            LauncherLayout.SupervisorExecutablePath(root, "1.2.2"));
    }
}

public sealed class RollbackTests
{
    private static string SeedRoot(TempDirectory temp, string previous = "1.2.2", string pointer = "1.2.3")
    {
        string root = Path.Combine(temp.Root, "Booth");
        Directory.CreateDirectory(Path.Combine(root, "state"));
        File.WriteAllText(Path.Combine(root, "state", "current-version"), pointer);
        return root;
    }

    private static void WriteUpdateState(string root, string json)
        => File.WriteAllText(Path.Combine(root, "state", "update.json"), json);

    private static string WriteSupervisor(string root, string version = "1.2.2")
    {
        string path = LauncherLayout.SupervisorExecutablePath(root, version);
        Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        File.WriteAllBytes(path, []);
        return path;
    }

    [Fact]
    public void PrepareAcceptsValidUpdateStateAndExistingSupervisor()
    {
        using var temp = new TempDirectory();
        string root = SeedRoot(temp);
        WriteUpdateState(root, """
            {"current":"1.2.3","previous":"1.2.2","pending":null,"attempts":0,"bad":[],
             "floor":"1.0.0","stage":"swapping","since":"2026-12-19T00:00:00Z","last_error":null}
            """);
        string supervisor = WriteSupervisor(root);
        RollbackPlan plan = LauncherRollback.Prepare(root);
        Assert.Equal("1.2.2", plan.PreviousVersion);
        Assert.Equal(LauncherLayout.CurrentVersionPath(root), plan.PointerPath);
        Assert.Equal(supervisor, plan.ServiceBinaryPath);
    }

    [Theory]
    [InlineData(null)]
    [InlineData("")]
    [InlineData("not json")]
    [InlineData("[]")]
    [InlineData("{}")]
    [InlineData("""{"previous":null}""")]
    [InlineData("""{"previous":12}""")]
    [InlineData("""{"previous":""}""")]
    [InlineData("""{"previous":"1.2"}""")]
    [InlineData("""{"previous":"01.2.2"}""")]
    [InlineData("""{"previous":"1.2.2.0"}""")]
    [InlineData("""{"previous":"1.2.2"} trailing""")]
    public void PrepareRejectsInvalidUpdateStateWithoutChangingPointer(string? json)
    {
        using var temp = new TempDirectory();
        string root = SeedRoot(temp);
        if (json is not null) WriteUpdateState(root, json);
        string pointer = LauncherLayout.CurrentVersionPath(root);
        Assert.Throws<InvalidDataException>(() => LauncherRollback.Prepare(root));
        Assert.Equal("1.2.3", File.ReadAllText(pointer));
    }

    [Fact]
    public void PrepareRejectsMissingPreviousSupervisorExecutable()
    {
        using var temp = new TempDirectory();
        string root = SeedRoot(temp);
        WriteUpdateState(root, """{"previous":"1.2.2"}""");
        InvalidDataException error = Assert.Throws<InvalidDataException>(() => LauncherRollback.Prepare(root));
        Assert.Contains("previous Supervisor executable not found", error.Message, StringComparison.Ordinal);
        Assert.Equal("1.2.3", File.ReadAllText(LauncherLayout.CurrentVersionPath(root)));
    }

    [Fact]
    public void ExecuteWritesPointerBeforeConfiguringService()
    {
        using var temp = new TempDirectory();
        string root = SeedRoot(temp);
        WriteUpdateState(root, """{"previous":"1.2.2"}""");
        string supervisor = WriteSupervisor(root);
        RollbackPlan plan = LauncherRollback.Prepare(root);
        var order = new List<string>();
        LauncherRollback.Execute(plan,
            (path, value) =>
            {
                order.Add("pointer");
                AtomicFile.WriteAllText(path, value);
            },
            binaryPath => order.Add("service:" + binaryPath));
        Assert.Equal(new[] { "pointer", "service:" + supervisor }, order);
        Assert.Equal("1.2.2", File.ReadAllText(LauncherLayout.CurrentVersionPath(root)));
    }

    [Fact]
    public async Task RollbackCliFailsPreconditionsWithoutChangingPointer()
    {
        using var temp = new TempDirectory();
        string root = SeedRoot(temp);
        ProcessResult missing = await LauncherCli.RunAsync(["--rollback", "--booth-root", root]);
        Assert.Equal(1, missing.ExitCode);
        Assert.Contains("missing update state file", missing.Stderr, StringComparison.Ordinal);
        Assert.Equal("1.2.3", File.ReadAllText(LauncherLayout.CurrentVersionPath(root)));

        WriteUpdateState(root, """{"previous":"bad"}""");
        ProcessResult invalid = await LauncherCli.RunAsync(["--rollback", "--booth-root", root]);
        Assert.Equal(1, invalid.ExitCode);
        Assert.Contains("previous must be major.minor.patch", invalid.Stderr, StringComparison.Ordinal);
        Assert.Equal("1.2.3", File.ReadAllText(LauncherLayout.CurrentVersionPath(root)));

        WriteUpdateState(root, """{"previous":"1.2.2"}""");
        ProcessResult noBinary = await LauncherCli.RunAsync(["--rollback", "--booth-root", root]);
        Assert.Equal(1, noBinary.ExitCode);
        Assert.Contains("previous Supervisor executable not found", noBinary.Stderr, StringComparison.Ordinal);
        Assert.Equal("1.2.3", File.ReadAllText(LauncherLayout.CurrentVersionPath(root)));
    }

    [Fact]
    public async Task RollbackCliRequiresWindowsWithoutChangingPointer()
    {
        if (OperatingSystem.IsWindows())
        {
            Assert.Skip("This test exercises the non-Windows guard.");
            return;
        }
        using var temp = new TempDirectory();
        string root = SeedRoot(temp);
        WriteUpdateState(root, """{"previous":"1.2.2"}""");
        WriteSupervisor(root);
        ProcessResult result = await LauncherCli.RunAsync(["--rollback", "--booth-root", root]);
        Assert.Equal(1, result.ExitCode);
        Assert.Contains("requires Windows", result.Stderr, StringComparison.Ordinal);
        Assert.Equal("1.2.3", File.ReadAllText(LauncherLayout.CurrentVersionPath(root)));
    }

    [Fact]
    public void AtomicWriteReplacesContentAndLeavesNoTempFiles()
    {
        using var temp = new TempDirectory();
        string state = Path.Combine(temp.Root, "state");
        string pointer = Path.Combine(state, "current-version");
        AtomicFile.WriteAllText(pointer, "1.2.3");
        Assert.Equal("1.2.3", File.ReadAllText(pointer));
        AtomicFile.WriteAllText(pointer, "1.2.2");
        Assert.Equal("1.2.2", File.ReadAllText(pointer));
        Assert.Equal(new[] { "current-version" }, Directory.GetFiles(state).Select(f => Path.GetFileName(f)!).Order().ToArray());
    }
}

public sealed class LauncherProcessTests
{
    private static string PrepareApp(TempDirectory temp, string version = "1.2.3")
    {
        string root = Path.Combine(temp.Root, "Booth");
        Directory.CreateDirectory(Path.Combine(root, "state"));
        File.WriteAllText(Path.Combine(root, "state", "current-version"), version + "\n");
        return root;
    }

    private static string FakeApp(string root, string version, string script)
    {
        string appPath = LauncherLayout.AppExecutablePath(root, version);
        Directory.CreateDirectory(Path.GetDirectoryName(appPath)!);
        File.WriteAllText(appPath, script);
        if (!OperatingSystem.IsWindows())
        {
            File.SetUnixFileMode(appPath,
                UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute |
                UnixFileMode.GroupRead | UnixFileMode.GroupExecute |
                UnixFileMode.OtherRead | UnixFileMode.OtherExecute);
        }
        return appPath;
    }

    [Fact]
    public async Task SelfTestExitsZeroAndPrintsOk()
    {
        ProcessResult result = await LauncherCli.RunAsync(["--self-test"]);
        Assert.Equal(0, result.ExitCode);
        Assert.Equal("self-test: ok", result.Stdout.Trim());
        Assert.Equal("", result.Stderr);

        using var temp = new TempDirectory();
        ProcessResult withRoot = await LauncherCli.RunAsync(["--self-test", "--booth-root", temp.Root]);
        Assert.Equal(0, withRoot.ExitCode);
        Assert.Equal("self-test: ok", withRoot.Stdout.Trim());
        LauncherSelfTest.Run();
    }

    [Fact]
    public async Task VersionPrintsLauncherVersion()
    {
        Assert.Equal("1.0.1", LauncherInfo.Version);
        Assert.True(Version.TryParse(LauncherInfo.Version, out Version? parsed));
        Assert.Equal(3, parsed!.ToString().Split('.').Length);
        ProcessResult result = await LauncherCli.RunAsync(["--version"]);
        Assert.Equal(0, result.ExitCode);
        Assert.Equal(LauncherInfo.Version, result.Stdout.Trim());
        Assert.Equal("", result.Stderr);
    }

    [Fact]
    public async Task NormalRunRejectsMissingInvalidPointerAndMissingApp()
    {
        using var temp = new TempDirectory();
        string root = Path.Combine(temp.Root, "Booth");
        Directory.CreateDirectory(root);
        ProcessResult missing = await LauncherCli.RunAsync(["--booth-root", root, "--root", "data"]);
        Assert.Equal(1, missing.ExitCode);
        Assert.Contains("missing current version", missing.Stderr, StringComparison.Ordinal);
        Assert.Equal("", missing.Stdout);

        Directory.CreateDirectory(Path.Combine(root, "state"));
        File.WriteAllText(Path.Combine(root, "state", "current-version"), "1.2");
        ProcessResult invalid = await LauncherCli.RunAsync(["--booth-root", root, "--root", "data"]);
        Assert.Equal(1, invalid.ExitCode);
        Assert.Contains("major.minor.patch", invalid.Stderr, StringComparison.Ordinal);

        File.WriteAllText(Path.Combine(root, "state", "current-version"), "1.2.3");
        ProcessResult noApp = await LauncherCli.RunAsync(["--booth-root", root]);
        Assert.Equal(1, noApp.ExitCode);
        Assert.Contains("App executable not found", noApp.Stderr, StringComparison.Ordinal);
    }

    [Theory]
    [InlineData(0)]
    [InlineData(7)]
    public async Task NormalRunForwardsArgumentsAndMirrorsExitCode(int exitCode)
    {
        if (OperatingSystem.IsWindows())
        {
            Assert.Skip("Fake App scripts require a POSIX shell.");
            return;
        }
        using var temp = new TempDirectory();
        string root = PrepareApp(temp);
        string output = Path.Combine(temp.Root, "args.txt");
        FakeApp(root, "1.2.3", """
            #!/bin/sh
            printf '%s\n' "$@" > "$BYKAMI_TEST_ARGS"
            exit $BYKAMI_TEST_EXIT
            """);
        ProcessResult result = await LauncherCli.RunAsync(
            ["--booth-root", root, "--root", Path.Combine(temp.Root, "data"), "--dev", "two words"],
            new Dictionary<string, string>
            {
                ["BYKAMI_TEST_ARGS"] = output,
                ["BYKAMI_TEST_EXIT"] = exitCode.ToString(System.Globalization.CultureInfo.InvariantCulture)
            });
        Assert.Equal(exitCode, result.ExitCode);
        Assert.Equal("", result.Stdout);
        Assert.Equal("", result.Stderr);
        string[] lines = File.ReadAllLines(output);
        Assert.Equal(new[] { "--root", Path.Combine(temp.Root, "data"), "--dev", "two words" }, lines);
    }
}
