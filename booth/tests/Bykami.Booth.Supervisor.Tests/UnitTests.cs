using System.Text;
using Bykami.Booth.Supervisor;
using Microsoft.Extensions.Logging;
using Xunit;

namespace Bykami.Booth.Supervisor.Tests;

public sealed class OptionsAndSchedulingTests
{
    [Fact]
    public void DefaultsMatchThePlan()
    {
        var options = new SupervisorOptions();
        Assert.Equal("bykami-booth", SupervisorOptions.DefaultPipeName);
        Assert.Equal("https://app.bykami.id", SupervisorOptions.DefaultApiBaseUrl);
        Assert.Equal("https://app.bykami.id/", options.ApiBaseUrl.AbsoluteUri);
        Assert.Equal("bykami-booth", options.PipeName);
        Assert.Equal(TimeSpan.FromSeconds(30), options.StatusTimeout);
        Assert.Equal(TimeSpan.FromSeconds(30), options.HeartbeatDefaultInterval);
        Assert.Equal(TimeSpan.FromSeconds(5), options.HeartbeatJitter);
        Assert.Equal(10, options.HeartbeatFailureThreshold);
        Assert.Equal(TimeSpan.FromSeconds(120), options.HeartbeatFailureBackoff);
        Assert.Equal(TimeSpan.FromSeconds(5), options.ExitGrace);
    }

    [Fact]
    public void ResolvesRootFromArgumentOrDefault()
    {
        using var temp = new TempRoot();
        Assert.Equal(Path.GetFullPath(temp.Root),
            SupervisorOptions.ResolveRoot(["--root", temp.Root]));
        Assert.Equal(Path.GetFullPath(SupervisorOptions.GetDefaultRoot()),
            SupervisorOptions.ResolveRoot([]));
        Assert.Equal(temp.Root, SupervisorOptions.Argument(["--root", temp.Root], "--root"));
        Assert.Null(SupervisorOptions.Argument([], "--root"));
        Assert.Null(SupervisorOptions.Argument(["--root"], "--root"));
    }

    [Fact]
    public void ParsesApiBaseUrlAndRejectsInvalidValues()
    {
        Assert.True(SupervisorOptions.TryParseApiBaseUrl("https://api.example.test/base", out Uri https));
        Assert.Equal("https://api.example.test/base", https.AbsoluteUri);
        Assert.True(SupervisorOptions.TryParseApiBaseUrl(" http://localhost:8080 ", out Uri local));
        Assert.Equal("http://localhost:8080/", local.AbsoluteUri);
        Assert.False(SupervisorOptions.TryParseApiBaseUrl("ftp://example.test", out _));
        Assert.False(SupervisorOptions.TryParseApiBaseUrl("https://example.test/?q=1", out _));
        Assert.False(SupervisorOptions.TryParseApiBaseUrl("https://example.test/#frag", out _));
        Assert.False(SupervisorOptions.TryParseApiBaseUrl("/relative", out _));
        Assert.False(SupervisorOptions.TryParseApiBaseUrl("", out _));
    }

    [Fact]
    public void ResolvesAllowedClientRootOverride()
    {
        using var temp = new TempRoot();
        string target = Path.Combine(temp.Root, "app");
        var options = new SupervisorOptions { Root = temp.Root, AllowedClientRoot = target };
        Assert.Equal(Path.GetFullPath(target), options.ResolveAllowedClientRoot());
        Assert.False(string.IsNullOrWhiteSpace(new SupervisorOptions().ResolveAllowedClientRoot()));
    }

    [Fact]
    public void ComparesSupervisorVersionsAndBuildsMachineInfo()
    {
        Assert.True(SupervisorInfo.IsVersionBelow("1.4.27", "1.4.28"));
        Assert.False(SupervisorInfo.IsVersionBelow("1.4.27", "1.4.27"));
        Assert.False(SupervisorInfo.IsVersionBelow("1.4.27", "1.4.27.0"));
        Assert.True(SupervisorInfo.IsVersionBelow("1.4.27-rc1", "1.4.27"));
        Assert.False(SupervisorInfo.IsVersionBelow("1.4.28", "1.4.27"));
        Assert.False(SupervisorInfo.IsVersionBelow("1.4.27", "bogus"));
        string version = SupervisorInfo.GetSupervisorVersion();
        Assert.False(string.IsNullOrWhiteSpace(version));
        Assert.DoesNotContain('+', version);
    }

    [Fact]
    public void HeartbeatDelayUsesResponseIntervalJitterAndFailureBackoff()
    {
        var fixedOptions = new SupervisorOptions
        {
            HeartbeatDefaultInterval = TimeSpan.FromSeconds(30),
            HeartbeatJitter = TimeSpan.FromSeconds(5),
            HeartbeatFailureThreshold = 10,
            HeartbeatFailureBackoff = TimeSpan.FromSeconds(120),
            ApplyJitter = interval => interval
        };
        Assert.Equal(TimeSpan.FromSeconds(32), HeartbeatTiming.NextDelay(0, TimeSpan.FromSeconds(32), fixedOptions));
        Assert.Equal(TimeSpan.FromSeconds(30), HeartbeatTiming.NextDelay(0, TimeSpan.Zero, fixedOptions));
        Assert.Equal(TimeSpan.FromSeconds(32), HeartbeatTiming.NextDelay(9, TimeSpan.FromSeconds(32), fixedOptions));
        Assert.Equal(TimeSpan.FromSeconds(120), HeartbeatTiming.NextDelay(10, TimeSpan.FromSeconds(32), fixedOptions));
        Assert.Equal(TimeSpan.FromSeconds(120), HeartbeatTiming.NextDelay(15, TimeSpan.FromSeconds(32), fixedOptions));
        Assert.Equal(TimeSpan.FromSeconds(32), HeartbeatTiming.NextDelay(0, TimeSpan.FromSeconds(32), fixedOptions));

        var jitterOptions = new SupervisorOptions
        {
            HeartbeatDefaultInterval = TimeSpan.FromSeconds(30),
            HeartbeatJitter = TimeSpan.FromSeconds(5),
            HeartbeatFailureThreshold = 10,
            HeartbeatFailureBackoff = TimeSpan.FromSeconds(120)
        };
        var random = new Random(12345);
        for (int i = 0; i < 200; i++)
        {
            TimeSpan delay = HeartbeatTiming.NextDelay(0, TimeSpan.FromSeconds(30), jitterOptions, random);
            Assert.InRange(delay, TimeSpan.FromSeconds(25), TimeSpan.FromSeconds(35));
        }
    }

    [Fact]
    public void RollingFileLoggerPrunesAndRotatesDaily()
    {
        using var temp = new TempRoot();
        string logs = Path.Combine(temp.Root, "logs");
        Directory.CreateDirectory(logs);
        string expired = Path.Combine(logs, "supervisor-20200101.log");
        File.WriteAllText(expired, "expired\n");
        File.SetLastWriteTimeUtc(expired, DateTime.UtcNow.AddDays(-30));
        DateTime recentDate = DateTime.UtcNow.AddDays(-5);
        string recent = Path.Combine(logs, $"supervisor-{recentDate:yyyyMMdd}.log");
        File.WriteAllText(recent, "recent\n");
        File.SetLastWriteTimeUtc(recent, recentDate);
        string current = Path.Combine(logs, "supervisor.log");
        File.WriteAllText(current, "previous\n");
        DateTime previousDate = DateTime.UtcNow.AddDays(-2);
        File.SetLastWriteTimeUtc(current, previousDate);

        using (var provider = new RollingFileLoggerProvider(logs))
        {
            ILogger logger = provider.CreateLogger("Test.Category");
            logger.LogInformation("hello {Value}", "world");
            Assert.False(File.Exists(expired));
            Assert.True(File.Exists(recent));
            string archive = Path.Combine(logs, $"supervisor-{previousDate:yyyyMMdd}.log");
            Assert.True(File.Exists(archive));
            Assert.Contains("previous", File.ReadAllText(archive));
            string written = File.ReadAllText(current);
            Assert.DoesNotContain("previous", written);
            Assert.Contains("[Information] Test.Category: hello world", written);
        }
    }
}
