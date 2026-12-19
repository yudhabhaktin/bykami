using System.ComponentModel;
using System.Diagnostics;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Protocol;
using Microsoft.Data.Sqlite;
using Activity = Bykami.Booth.Core.Activity;

namespace Bykami.Booth.Supervisor;

public sealed record SelfTestResult(bool Ok, int ExitCode = 0, string? Error = null);

/// <summary>
/// Timings for the Supervisor updater. Every wait is bounded and injectable so
/// tests can run the whole state machine deterministically.
/// </summary>
public sealed class UpdaterOptions
{
    public TimeSpan CheckInterval { get; init; } = TimeSpan.FromSeconds(2);
    public TimeSpan SelfTestTimeout { get; init; } = TimeSpan.FromSeconds(60);
    public TimeSpan AppExitTimeout { get; init; } = TimeSpan.FromSeconds(30);
    public TimeSpan HelloTimeout { get; init; } = TimeSpan.FromSeconds(120);
    public TimeSpan Probation { get; init; } = TimeSpan.FromMinutes(10);
    public TimeSpan PollInterval { get; init; } = TimeSpan.FromMilliseconds(250);
    public TimeSpan ConfigRefreshInterval { get; init; } = TimeSpan.FromMinutes(5);
    public int MaxDownloadAttempts { get; init; } = 3;
    public TimeSpan DownloadRetryDelay { get; init; } = TimeSpan.FromSeconds(2);
    public TimeSpan ServiceStopTimeout { get; init; } = TimeSpan.FromSeconds(30);
    public TimeSpan ServiceStartTimeout { get; init; } = TimeSpan.FromSeconds(30);
    public TimeSpan ServicePollInterval { get; init; } = TimeSpan.FromMilliseconds(500);
}

/// <summary>
/// Side-effecting dependencies of the updater. Production uses the defaults;
/// tests inject fakes so no network, process, service or pipe call leaves the
/// test process.
/// </summary>
public sealed record UpdaterDependencies
{
    /// <summary>Override for <see cref="ReleaseKeys.ReleasePublicKeyPem"/>; null uses the compiled placeholder.</summary>
    public string? ReleasePublicKeyPem { get; init; }
    public HttpClient? DownloadClient { get; init; }
    public HttpMessageHandler? DownloadHandler { get; init; }
    public Func<string, string, TimeSpan, Task<SelfTestResult>>? SelfTestRunner { get; init; }
    public IServiceController? ServiceController { get; init; }
    public IUpdaterPipe? Pipe { get; init; }
    public Action<string, IReadOnlyList<string>>? LaunchDetached { get; init; }
    public Func<int, bool>? IsProcessAlive { get; init; }
    public Func<int, bool>? KillProcess { get; init; }
    public Func<string, LiveSessionProbeResult>? LiveSessionChecker { get; init; }
    public Func<TimeSpan, CancellationToken, Task>? Delay { get; init; }
    public TimeProvider? Time { get; init; }
    public UpdaterOptions? Options { get; init; }
}

internal interface IUpdaterHost
{
    BoothRelease? DesiredRelease { get; }
    string? LastMinimumVersion { get; }
    int? KnownConfigVersion { get; }
    string? OutletTimezone { get; }
    Activity GetActivity(DateTimeOffset now);
    int? AppPid { get; }
    long AppHelloCount { get; }
    long WatchdogKillCount { get; }
    bool IsAppReadyForVersion(string version, DateTimeOffset now);
    void SetUpdateStatus(string state, string? target, string? error);
}

public interface IUpdaterPipe
{
    Task<bool> SendAsync(PipeMessage message, CancellationToken cancellationToken);
}

internal sealed class NoopUpdaterPipe : IUpdaterPipe
{
    public static NoopUpdaterPipe Instance { get; } = new();

    public Task<bool> SendAsync(PipeMessage message, CancellationToken cancellationToken) => Task.FromResult(false);
}

public enum LiveSessionProbeResult
{
    None,
    Live,
    Unknown
}

/// <summary>
/// Read-only check used when the App is unresponsive: a hung App is a reason to
/// update only when no live session row exists.
/// </summary>
internal static class SqliteLiveSessionProbe
{
    public static LiveSessionProbeResult Check(string databasePath)
    {
        if (string.IsNullOrWhiteSpace(databasePath)) return LiveSessionProbeResult.Unknown;
        try
        {
            if (!File.Exists(databasePath)) return LiveSessionProbeResult.None;
            var builder = new SqliteConnectionStringBuilder
            {
                DataSource = databasePath,
                Mode = SqliteOpenMode.ReadOnly,
                Pooling = false
            };
            using var connection = new SqliteConnection(builder.ToString());
            connection.Open();
            using SqliteCommand command = connection.CreateCommand();
            command.CommandText = "SELECT 1 FROM sessions WHERE state IN ('awaiting_payment','open') LIMIT 1";
            object? result = command.ExecuteScalar();
            return result is null or DBNull ? LiveSessionProbeResult.None : LiveSessionProbeResult.Live;
        }
        catch (Exception error) when (error is SqliteException or IOException or UnauthorizedAccessException
            or InvalidOperationException or NotSupportedException)
        {
            return LiveSessionProbeResult.Unknown;
        }
    }
}

internal static class SelfTestProcess
{
    public static async Task<SelfTestResult> RunAsync(string executablePath, string arguments, TimeSpan timeout)
    {
        try
        {
            var info = new ProcessStartInfo
            {
                FileName = executablePath,
                Arguments = arguments,
                UseShellExecute = false,
                CreateNoWindow = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true
            };
            using Process? process = Process.Start(info);
            if (process is null) return new SelfTestResult(false, -1, "could not start");
            Task<string> stdout = process.StandardOutput.ReadToEndAsync();
            Task<string> stderr = process.StandardError.ReadToEndAsync();
            using var timeoutCts = new CancellationTokenSource(timeout <= TimeSpan.Zero ? TimeSpan.FromMilliseconds(1) : timeout);
            try
            {
                await process.WaitForExitAsync(timeoutCts.Token);
            }
            catch (OperationCanceledException)
            {
                try
                {
                    if (!process.HasExited) process.Kill(entireProcessTree: true);
                }
                catch (Exception error) when (error is InvalidOperationException or Win32Exception or NotSupportedException)
                {
                }
                await Task.WhenAny(Task.WhenAll(stdout, stderr), Task.Delay(1000));
                return new SelfTestResult(false, -1, "timed out");
            }
            await Task.WhenAll(stdout, stderr);
            return process.ExitCode == 0
                ? new SelfTestResult(true, 0)
                : new SelfTestResult(false, process.ExitCode, $"exit code {process.ExitCode}");
        }
        catch (Exception error) when (error is IOException or InvalidOperationException or UnauthorizedAccessException
            or System.ComponentModel.Win32Exception or NotSupportedException)
        {
            return new SelfTestResult(false, -1, error.GetType().Name);
        }
    }
}
