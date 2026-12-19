using System.Diagnostics;
using System.Security.Cryptography;
using Bykami.Booth;
using Bykami.Booth.Core;
using Bykami.Booth.Supervisor;
using Xunit;

namespace Bykami.Booth.Supervisor.Tests;

public sealed class SelfTestTests
{
    private sealed record CliResult(int ExitCode, string Stdout, string Stderr);

    private static async Task<CliResult> RunSupervisorCliAsync(params string[] args)
    {
        var startInfo = new ProcessStartInfo
        {
            FileName = Environment.GetEnvironmentVariable("DOTNET_HOST_PATH") ?? "dotnet",
            UseShellExecute = false,
            RedirectStandardOutput = true,
            RedirectStandardError = true
        };
        startInfo.ArgumentList.Add(typeof(SupervisorSelfTest).Assembly.Location);
        foreach (string arg in args) startInfo.ArgumentList.Add(arg);
        using var process = Process.Start(startInfo)
            ?? throw new InvalidOperationException("Could not start dotnet supervisor");
        Task<string> stdout = process.StandardOutput.ReadToEndAsync();
        Task<string> stderr = process.StandardError.ReadToEndAsync();
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(60));
        try
        {
            await process.WaitForExitAsync(timeout.Token);
        }
        catch (OperationCanceledException)
        {
            process.Kill(entireProcessTree: true);
            throw new TimeoutException("Supervisor self-test process timed out");
        }
        return new CliResult(process.ExitCode, await stdout, await stderr);
    }

    private static string Listing(string root)
        => string.Join("\n", Directory.GetFileSystemEntries(root).Select(Path.GetFileName).Order());

    [Fact]
    public void RunsWithoutExistingDatabaseOrRootAndLeavesThemUntouched()
    {
        using var temp = new TempRoot();
        string before = Listing(temp.Root);
        SupervisorSelfTest.Run(["--self-test", "--root", temp.Root]);
        Assert.Equal(before, Listing(temp.Root));
        Assert.False(File.Exists(Path.Combine(temp.Root, "booth.db")));
        Assert.False(Directory.Exists(Path.Combine(temp.Root, "backups")));

        string missingRoot = Path.Combine(temp.Root, "missing-root");
        SupervisorSelfTest.Run(["--self-test", "--root", missingRoot]);
        Assert.False(Directory.Exists(missingRoot));
    }

    [Fact]
    public async Task CopiesExistingDatabaseAndLeavesItByteIdentical()
    {
        using var temp = new TempRoot();
        string database = Path.Combine(temp.Root, "booth.db");
        using (var store = Store.Open(database))
        {
            store.EnqueueEvent("selftest");
        }
        byte[] before = SHA256.HashData(File.ReadAllBytes(database));
        string beforeListing = Listing(temp.Root);
        SupervisorSelfTest.Run(["--self-test", "--root", temp.Root]);
        Assert.Equal(before, SHA256.HashData(File.ReadAllBytes(database)));
        Assert.Equal(beforeListing, Listing(temp.Root));
        Assert.False(Directory.Exists(Path.Combine(temp.Root, "backups")));

        CliResult cli = await RunSupervisorCliAsync("--self-test", "--root", temp.Root);
        Assert.Equal(0, cli.ExitCode);
        Assert.Equal("self-test: ok", cli.Stdout.Trim());
        Assert.Equal("", cli.Stderr);
        Assert.Equal(before, SHA256.HashData(File.ReadAllBytes(database)));
    }

    [Fact]
    public void CopiesDatabaseWhileItIsOpen()
    {
        using var temp = new TempRoot();
        string database = Path.Combine(temp.Root, "booth.db");
        using var store = Store.Open(database);
        store.EnqueueEvent("live");
        SupervisorSelfTest.Run(["--self-test", "--root", temp.Root]);
    }

    [Fact]
    public void FailsOnMalformedDeviceSettingsButToleratesInvalidApiBaseUrlLikeStartup()
    {
        using var temp = new TempRoot();
        string settingsPath = Path.Combine(temp.Root, "device.json");
        File.WriteAllText(settingsPath, "{not json");
        Assert.ThrowsAny<Exception>(() => SupervisorSelfTest.Run(["--self-test", "--root", temp.Root]));

        File.WriteAllText(settingsPath, """{"api_base_url":"ftp://invalid.example.test"}""");
        SupervisorSelfTest.Run(["--self-test", "--root", temp.Root]);
    }

    [Fact]
    public async Task CliFailsWithStderrOnMalformedSettings()
    {
        using var temp = new TempRoot();
        File.WriteAllText(Path.Combine(temp.Root, "device.json"), "{not json");
        CliResult result = await RunSupervisorCliAsync("--self-test", "--root", temp.Root);
        Assert.Equal(1, result.ExitCode);
        Assert.DoesNotContain("self-test: ok", result.Stdout);
        Assert.False(string.IsNullOrWhiteSpace(result.Stderr));
    }

    [Fact]
    public void OptionsValidateAcceptsDefaultsAndRejectsInvalidValues()
    {
        new SupervisorOptions().Validate();
        using var temp = new TempRoot();
        new SupervisorOptions { Root = temp.Root }.Validate();

        var invalid = new (string Name, Func<SupervisorOptions> Create)[]
        {
            ("empty root", () => new SupervisorOptions { Root = "" }),
            ("relative root", () => new SupervisorOptions { Root = "relative/root" }),
            ("ftp url", () => new SupervisorOptions { Root = temp.Root, ApiBaseUrl = new Uri("ftp://example.test") }),
            ("url query", () => new SupervisorOptions { Root = temp.Root, ApiBaseUrl = new Uri("https://example.test/?q=1") }),
            ("url fragment", () => new SupervisorOptions { Root = temp.Root, ApiBaseUrl = new Uri("https://example.test/#frag") }),
            ("empty pipe", () => new SupervisorOptions { Root = temp.Root, PipeName = "" }),
            ("pipe slash", () => new SupervisorOptions { Root = temp.Root, PipeName = "a/b" }),
            ("empty version", () => new SupervisorOptions { Root = temp.Root, SupervisorVersion = "" }),
            ("empty launcher version", () => new SupervisorOptions { Root = temp.Root, LauncherVersion = "" }),
            ("zero status timeout", () => new SupervisorOptions { Root = temp.Root, StatusTimeout = TimeSpan.Zero }),
            ("zero watchdog", () => new SupervisorOptions { Root = temp.Root, WatchdogInterval = TimeSpan.Zero }),
            ("zero heartbeat interval", () => new SupervisorOptions { Root = temp.Root, HeartbeatDefaultInterval = TimeSpan.Zero }),
            ("zero failure threshold", () => new SupervisorOptions { Root = temp.Root, HeartbeatFailureThreshold = 0 }),
            ("negative backoff", () => new SupervisorOptions { Root = temp.Root, HeartbeatFailureBackoff = TimeSpan.FromSeconds(-1) }),
            ("negative exit grace", () => new SupervisorOptions { Root = temp.Root, ExitGrace = TimeSpan.FromSeconds(-1) }),
            ("negative skew warning", () => new SupervisorOptions { Root = temp.Root, SkewWarning = TimeSpan.FromSeconds(-1) }),
            ("negative jitter", () => new SupervisorOptions { Root = temp.Root, HeartbeatJitter = TimeSpan.FromSeconds(-1) })
        };
        foreach (var (name, create) in invalid)
        {
            SupervisorOptions options = create();
            Assert.Throws<InvalidOperationException>(() => options.Validate());
            Assert.NotNull(name);
        }
    }

    [Fact]
    public void ReleaseKeyPlaceholderIsEmptyOrSpkiPem()
    {
        string pem = ReleaseKeys.ReleasePublicKeyPem;
        Assert.NotNull(pem);
        Assert.True(pem.Length == 0 || pem.Contains("BEGIN PUBLIC KEY", StringComparison.Ordinal));
    }
}
