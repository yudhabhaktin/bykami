using System.ComponentModel;
using System.Diagnostics;
using System.Globalization;
using System.IO.Compression;
using System.Net;
using System.Net.Http.Headers;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Protocol;
using Microsoft.Extensions.Logging;
using Activity = Bykami.Booth.Core.Activity;

namespace Bykami.Booth.Supervisor;

internal sealed class UpdateConfigFetcher
{
    private readonly BoothApiClient api;
    private readonly ILogger logger;
    private readonly object gate = new();
    private BoothConfig? current;
    private int? version;
    private string? etag;
    private int? lastKnownVersion;
    private DateTimeOffset? lastAttemptAt;

    public UpdateConfigFetcher(BoothApiClient api, ILogger logger)
    {
        this.api = api ?? throw new ArgumentNullException(nameof(api));
        this.logger = logger ?? throw new ArgumentNullException(nameof(logger));
    }

    public BoothConfig? Current
    {
        get { lock (gate) return current; }
    }

    public string? ETag
    {
        get { lock (gate) return etag; }
    }

    /// <summary>
    /// Fetches GET /v1/booth/config when the heartbeat's cloud config version
    /// changed, no config has been fetched yet, or the refresh interval (5 min)
    /// elapsed. Sends the cached ETag as If-None-Match. Failures keep the last
    /// applied config and are logged without secrets.
    /// </summary>
    public async Task<bool> EnsureFreshAsync(int? knownConfigVersion, DateTimeOffset now, TimeSpan interval,
        CancellationToken cancellationToken)
    {
        string? cachedEtag;
        lock (gate)
        {
            bool due = lastAttemptAt is null ||
                (knownConfigVersion is int known && known != lastKnownVersion) ||
                now - lastAttemptAt.Value >= interval;
            if (!due) return false;
            lastAttemptAt = now;
            lastKnownVersion = knownConfigVersion;
            cachedEtag = etag;
        }
        try
        {
            BoothConfigResponse response = await api.GetConfigAsync(cachedEtag, cancellationToken);
            if (response.NotModified) return false;
            if (response.RawJson is null || response.Version is not int documentVersion)
            {
                logger.LogWarning("Config response is missing a document or version");
                return false;
            }
            BoothConfig config;
            try
            {
                config = BoothConfig.Parse(response.RawJson);
            }
            catch (BoothConfigException error)
            {
                logger.LogWarning("Config response is invalid: {Error}", error.Message);
                return false;
            }
            if (config.Version != documentVersion)
            {
                logger.LogWarning("Config document version does not match the response ETag version");
                return false;
            }
            lock (gate)
            {
                current = config;
                version = documentVersion;
                etag = response.ETag ?? "\"" + documentVersion.ToString(CultureInfo.InvariantCulture) + "\"";
            }
            return true;
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (BoothApiException error)
        {
            logger.LogWarning("Config fetch failed: HTTP {Status}", (int)error.StatusCode);
            return false;
        }
        catch (BoothApiTransportException error)
        {
            logger.LogWarning("Config fetch failed (timed out: {TimedOut})", error.TimedOut);
            return false;
        }
        catch (BoothApiProtocolException)
        {
            logger.LogWarning("Config fetch returned an invalid response");
            return false;
        }
        catch (InvalidOperationException)
        {
            logger.LogWarning("Config fetch skipped: the booth is not enrolled");
            return false;
        }
    }
}

internal sealed class SupervisorUpdaterPipe : IUpdaterPipe
{
    private readonly SupervisorState state;

    public SupervisorUpdaterPipe(SupervisorState state) => this.state = state;

    public async Task<bool> SendAsync(PipeMessage message, CancellationToken cancellationToken)
    {
        PipeConnection? connection = state.ActiveConnection;
        if (connection is null) return false;
        bool sent = await connection.SendAsync(message, cancellationToken);
        if (sent && message is UpdateStatusMessage update)
            state.MarkUpdateStatusDelivered(update.State, update.Target);
        return sent;
    }
}

/// <summary>
/// Supervisor OTA updater state machine (plan §8.6): decide, verify, download
/// with range resume, safe extract, self-test, wait for idle, swap, boot
/// verification with probation, commit/prune and rollback.
/// </summary>
internal sealed class Updater
{
    private enum DownloadOutcome { Ok, Transient, Bad }
    private enum ExtractOutcome { Ok, Transient, Bad }

    private sealed record StagedUpdate(string Version, string Fingerprint, Manifest Manifest, bool Urgent,
        string TargetDirectory);

    private sealed class UnsafeArchiveException(string message) : Exception(message);

    private readonly SupervisorOptions options;
    private readonly IUpdaterHost host;
    private readonly BoothApiClient api;
    private readonly ILogger logger;
    private readonly TimeProvider time;
    private readonly Func<TimeSpan, CancellationToken, Task> delay;
    private readonly UpdaterOptions settings;
    private readonly UpdaterDependencies dependencies;
    private readonly HttpClient downloadClient;
    private readonly UpdateConfigFetcher configFetcher;
    private readonly string updateStatePath;
    private readonly string versionsDirectory;
    private readonly string keyPem;
    private readonly Func<string, string, TimeSpan, Task<SelfTestResult>> selfTestRunner;
    private readonly IServiceController serviceController;
    private readonly IUpdaterPipe pipe;
    private readonly Action<string, IReadOnlyList<string>> launchDetached;
    private readonly Func<int, bool> isProcessAlive;
    private readonly Func<int, bool> killProcess;
    private readonly Func<string, LiveSessionProbeResult> liveSessionChecker;
    private readonly SemaphoreSlim gate = new(1, 1);

    private ECDsa? releaseKey;
    private bool keyInitialized;
    private StagedUpdate? staged;
    private bool restartTriggered;
    private string? lastReportedState;
    private string? lastReportedTarget;
    private string? lastReportedError;
    private string? badGenerationVersion;
    private string? badGenerationFingerprint;
    private string? warnedZone;

    public Updater(SupervisorOptions options, IUpdaterHost host, BoothApiClient api, ILogger logger,
        UpdaterDependencies? dependencies = null, TimeProvider? timeProvider = null)
    {
        this.options = options ?? throw new ArgumentNullException(nameof(options));
        this.host = host ?? throw new ArgumentNullException(nameof(host));
        this.api = api ?? throw new ArgumentNullException(nameof(api));
        this.logger = logger ?? throw new ArgumentNullException(nameof(logger));
        this.dependencies = dependencies ?? new UpdaterDependencies();
        settings = this.dependencies.Options ?? new UpdaterOptions();
        time = this.dependencies.Time ?? timeProvider ?? TimeProvider.System;
        delay = this.dependencies.Delay ?? ((delta, token) => Task.Delay(delta, time, token));
        downloadClient = this.dependencies.DownloadClient ??
            (this.dependencies.DownloadHandler is not null
                ? new HttpClient(this.dependencies.DownloadHandler, disposeHandler: false)
                : new HttpClient());
        configFetcher = new UpdateConfigFetcher(api, logger);
        updateStatePath = UpdateStateStore.UpdateStatePath(options.UpdateRoot);
        versionsDirectory = Path.Combine(options.UpdateRoot, "versions");
        keyPem = this.dependencies.ReleasePublicKeyPem ?? ReleaseKeys.ReleasePublicKeyPem;
        selfTestRunner = this.dependencies.SelfTestRunner ?? SelfTestProcess.RunAsync;
        serviceController = this.dependencies.ServiceController ?? new WindowsServiceController();
        pipe = this.dependencies.Pipe ??
            (host is SupervisorState state ? new SupervisorUpdaterPipe(state) : NoopUpdaterPipe.Instance);
        launchDetached = this.dependencies.LaunchDetached ?? ((exe, args) => DetachedProcess.Start(exe, args));
        isProcessAlive = this.dependencies.IsProcessAlive ?? DefaultIsProcessAlive;
        killProcess = this.dependencies.KillProcess ?? (pid => SupervisorInfo.TryKillProcess(pid, out _));
        liveSessionChecker = this.dependencies.LiveSessionChecker ??
            (path => SqliteLiveSessionProbe.Check(path));
    }

    public async Task RunAsync(CancellationToken cancellationToken)
    {
        try
        {
            await VerifyPendingAsync(cancellationToken);
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            return;
        }
        catch (Exception error)
        {
            logger.LogError(error, "Update boot verification failed");
        }
        if (restartTriggered) return;
        while (!cancellationToken.IsCancellationRequested && !restartTriggered)
        {
            try
            {
                await TickAsync(cancellationToken);
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
                break;
            }
            catch (Exception error)
            {
                logger.LogError(error, "Update check failed");
            }
            if (restartTriggered) break;
            try
            {
                await delay(settings.CheckInterval, cancellationToken);
            }
            catch (OperationCanceledException)
            {
                break;
            }
        }
    }

    public async Task TickAsync(CancellationToken cancellationToken = default)
    {
        await gate.WaitAsync(cancellationToken);
        try
        {
            await TickLockedAsync(cancellationToken);
        }
        finally
        {
            gate.Release();
        }
    }

    public async Task VerifyPendingAsync(CancellationToken cancellationToken = default)
    {
        await gate.WaitAsync(cancellationToken);
        try
        {
            await VerifyPendingLockedAsync(cancellationToken);
        }
        finally
        {
            gate.Release();
        }
    }

    private async Task VerifyPendingLockedAsync(CancellationToken cancellationToken)
    {
        DateTimeOffset now = time.GetUtcNow();
        UpdateState? loaded = LoadState(now, create: true);
        if (loaded is null) return;
        UpdateState state = loaded;
        string? pointer = TryReadPointer();
        if (state.Pending is null || state.Pending != options.SupervisorVersion ||
            pointer != state.Pending || state.Stage is not (UpdateStages.Swapping or UpdateStages.Verifying))
        {
            if (state.Pending is null && state.Stage == UpdateStages.RolledBack)
                host.SetUpdateStatus("rolled_back", null, state.LastError);
            return;
        }
        string target = state.Pending;
        state = state with
        {
            Attempts = state.Attempts + 1,
            Stage = UpdateStages.Verifying,
            Since = now
        };
        UpdateStateStore.Save(updateStatePath, state);
        logger.LogInformation("Boot verification for {Version} attempt {Attempt}", target, state.Attempts);
        await ReportStatusAsync("verifying", target, null, force: true, cancellationToken);
        if (state.Attempts > 3)
        {
            logger.LogWarning("Update to {Version} exceeded boot attempts ({Attempts}); rolling back",
                target, state.Attempts);
            await RollbackAsync(state, target, "too many boot attempts", cancellationToken);
            return;
        }
        if (!await WaitForAppReadyAsync(target, cancellationToken))
        {
            logger.LogWarning(
                "App version {Version} did not report hello+idle within {Timeout}s; rolling back",
                target, settings.HelloTimeout.TotalSeconds);
            await RollbackAsync(state, target, "app did not start", cancellationToken);
            return;
        }
        string? probationFailure = await WaitForProbationAsync(cancellationToken);
        if (probationFailure is not null)
        {
            logger.LogWarning("Update to {Version} failed probation ({Reason}); rolling back",
                target, probationFailure);
            await RollbackAsync(state, target, probationFailure, cancellationToken);
            return;
        }
        await CommitAsync(state, target, cancellationToken);
    }

    private async Task<bool> WaitForAppReadyAsync(string version, CancellationToken cancellationToken)
    {
        DateTimeOffset deadline = time.GetUtcNow() + settings.HelloTimeout;
        while (true)
        {
            DateTimeOffset now = time.GetUtcNow();
            if (host.IsAppReadyForVersion(version, now)) return true;
            if (now >= deadline) return false;
            TimeSpan wait = deadline - now;
            if (settings.PollInterval > TimeSpan.Zero && wait > settings.PollInterval) wait = settings.PollInterval;
            if (wait <= TimeSpan.Zero) wait = TimeSpan.FromMilliseconds(1);
            await delay(wait, cancellationToken);
        }
    }

    private async Task<string?> WaitForProbationAsync(CancellationToken cancellationToken)
    {
        long hellos = host.AppHelloCount;
        long kills = host.WatchdogKillCount;
        DateTimeOffset end = time.GetUtcNow() + settings.Probation;
        while (true)
        {
            if (host.WatchdogKillCount > kills) return "watchdog kill";
            if (host.AppHelloCount - hellos >= 2) return "app restarted";
            DateTimeOffset now = time.GetUtcNow();
            if (now >= end) return null;
            TimeSpan wait = end - now;
            if (settings.PollInterval > TimeSpan.Zero && wait > settings.PollInterval) wait = settings.PollInterval;
            if (wait <= TimeSpan.Zero) wait = TimeSpan.FromMilliseconds(1);
            await delay(wait, cancellationToken);
        }
    }

    private async Task CommitAsync(UpdateState state, string target, CancellationToken cancellationToken)
    {
        DateTimeOffset now = time.GetUtcNow();
        string previous = state.Previous ?? state.Current;
        UpdateState next = state with
        {
            Current = target,
            Previous = previous,
            Pending = null,
            Attempts = 0,
            Floor = state.Floor ?? previous,
            Stage = UpdateStages.Idle,
            Since = now,
            LastError = null
        };
        UpdateStateStore.Save(updateStatePath, next);
        PruneVersions(target, previous);
        staged = null;
        await ReportStatusAsync("committed", target, null, force: true, cancellationToken);
        logger.LogInformation("Committed update to {Version} (previous {Previous})", target, previous);
    }

    private void PruneVersions(string current, string previous)
    {
        if (!Directory.Exists(versionsDirectory)) return;
        foreach (string directory in Directory.EnumerateDirectories(versionsDirectory))
        {
            string name = Path.GetFileName(directory);
            if (string.Equals(name, current, StringComparison.Ordinal) ||
                string.Equals(name, previous, StringComparison.Ordinal)) continue;
            try
            {
                Directory.Delete(directory, recursive: true);
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                logger.LogWarning("Could not prune old version directory {Directory} ({Error})",
                    name, error.Message);
            }
        }
    }

    internal async Task<bool> RollbackAsync(UpdateState state, string badVersion, string reason,
        CancellationToken cancellationToken)
    {
        DateTimeOffset now = time.GetUtcNow();
        UpdateState effective = state;
        try
        {
            UpdateState? disk = UpdateStateStore.Load(updateStatePath);
            if (disk is not null) effective = disk;
        }
        catch (InvalidDataException)
        {
        }
        string? previous = effective.Previous;
        if (previous is null && !string.Equals(effective.Current, badVersion, StringComparison.Ordinal))
            previous = effective.Current;
        if (previous is null || !Updates.IsCanonicalVersion(previous))
        {
            logger.LogError("Cannot roll back {Version}: previous version is missing or invalid", badVersion);
            try
            {
                UpdateStateStore.Save(updateStatePath, effective with
                {
                    LastError = reason,
                    Stage = UpdateStages.Idle,
                    Since = now,
                    Pending = null
                });
            }
            catch (InvalidDataException)
            {
            }
            return false;
        }
        bool already = effective.Stage == UpdateStages.RolledBack && effective.Pending is null &&
            effective.Bad.Contains(badVersion) && effective.Current == previous;
        string previousSupervisor = Path.Combine(versionsDirectory, previous, "supervisor",
            "Bykami.Booth.Supervisor.exe");
        if (already)
        {
            UpdateStateStore.WriteCurrentVersion(options.UpdateRoot, previous);
            try
            {
                serviceController.ChangeImagePath(previousSupervisor);
            }
            catch (Exception error) when (error is not OperationCanceledException)
            {
                logger.LogError("Could not restore the service image path for {Version} ({Type}: {Error})",
                    previous, error.GetType().Name, error.Message);
                return false;
            }
            staged = null;
            badGenerationVersion = badVersion;
            badGenerationFingerprint = null;
            return true;
        }
        IReadOnlyList<string> bad = effective.Bad.Contains(badVersion)
            ? effective.Bad
            : [.. effective.Bad, badVersion];
        UpdateState next = effective with
        {
            Current = previous,
            Previous = previous,
            Pending = null,
            Bad = bad,
            Stage = UpdateStages.RolledBack,
            Since = now,
            LastError = reason
        };
        UpdateStateStore.Save(updateStatePath, next);
        logger.LogWarning("Rolling back {Version} to {Previous}: {Reason}", badVersion, previous, reason);
        UpdateStateStore.WriteCurrentVersion(options.UpdateRoot, previous);
        try
        {
            serviceController.ChangeImagePath(previousSupervisor);
        }
        catch (Exception error) when (error is not OperationCanceledException)
        {
            logger.LogError("Could not restore the service image path for {Version} ({Type}: {Error})",
                previous, error.GetType().Name, error.Message);
            return false;
        }
        if (!already)
        {
            await SendExitAndWaitAsync(host.AppPid, cancellationToken);
            try
            {
                launchDetached(previousSupervisor, ["--restart-service"]);
                restartTriggered = true;
            }
            catch (Exception error) when (error is not OperationCanceledException)
            {
                logger.LogError("Could not restart the previous Supervisor ({Type}: {Error})",
                    error.GetType().Name, error.Message);
            }
        }
        staged = null;
        badGenerationVersion = badVersion;
        badGenerationFingerprint = null;
        await ReportStatusAsync("rolled_back", badVersion, reason, force: false, cancellationToken);
        return true;
    }

    private async Task TickLockedAsync(CancellationToken cancellationToken)
    {
        DateTimeOffset now = time.GetUtcNow();
        UpdateState? loaded = LoadState(now, create: true);
        if (loaded is null) return;
        UpdateState state = loaded;
        if (state.Pending is not null && state.Stage is UpdateStages.Swapping or UpdateStages.Verifying)
            return;

        BoothRelease? release = host.DesiredRelease;
        string? desired = release?.Version;
        if (release is null || string.IsNullOrWhiteSpace(desired))
        {
            staged = null;
            if (ResetStageIfActive(state, now, out UpdateState reset))
            {
                state = reset;
                UpdateStateStore.Save(updateStatePath, state);
            }
            if (lastReportedState is not null && lastReportedState != "idle")
                await ReportStatusAsync("idle", null, null, force: false, cancellationToken);
            return;
        }
        if (!Updates.IsCanonicalVersion(desired))
        {
            logger.LogWarning("Ignoring desired release with an invalid version");
            return;
        }
        if (!EnsureReleaseKey()) return;

        string fingerprint = ReleaseFingerprint(release);
        if (state.Bad.Contains(desired))
        {
            bool newGeneration = badGenerationVersion == desired &&
                badGenerationFingerprint is not null &&
                !string.Equals(badGenerationFingerprint, fingerprint, StringComparison.Ordinal);
            if (!newGeneration)
            {
                staged = null;
                if (ResetStageIfActive(state, now, out UpdateState reset))
                {
                    state = reset;
                    UpdateStateStore.Save(updateStatePath, state);
                }
                logger.LogDebug("Skipping update {Version}: marked bad", desired);
                await ReportStatusAsync("idle", null, state.LastError, force: false, cancellationToken);
                return;
            }
            state = state with
            {
                Bad = state.Bad.Where(version => version != desired).ToArray(),
                LastError = null
            };
            UpdateStateStore.Save(updateStatePath, state);
            badGenerationFingerprint = null;
            logger.LogInformation("Retrying {Version} for a new desired release generation", desired);
        }
        string floor = state.Floor ?? state.Current;
        if (Updates.IsBelow(desired, floor))
        {
            staged = null;
            if (ResetStageIfActive(state, now, out UpdateState reset))
            {
                state = reset;
                UpdateStateStore.Save(updateStatePath, state);
            }
            logger.LogInformation("Skipping update {Version}: below secure floor {Floor}", desired, floor);
            await ReportStatusAsync("idle", null, state.LastError, force: false, cancellationToken);
            return;
        }
        if (desired == state.Current)
        {
            staged = null;
            if (ResetStageIfActive(state, now, out UpdateState reset))
            {
                state = reset;
                UpdateStateStore.Save(updateStatePath, state);
            }
            if (!(lastReportedState == "committed" && lastReportedTarget == desired))
                await ReportStatusAsync("idle", null, null, force: false, cancellationToken);
            return;
        }

        Manifest manifest;
        bool urgent;
        bool reuse = staged is { } candidate && candidate.Version == desired &&
            candidate.Fingerprint == fingerprint && LayoutExists(candidate.TargetDirectory);
        if (!reuse)
        {
            staged = null;
            await ReportStatusAsync("available", desired, null, force: false, cancellationToken);
            await ReportStatusAsync("verifying", desired, null, force: false, cancellationToken);
            if (!TryVerifyRelease(release, desired, out manifest, out string verifyError))
            {
                await MarkBadAsync(state, desired, verifyError, fingerprint, now, cancellationToken);
                return;
            }
            urgent = release.Urgent || manifest.Urgent;
            string newFloor = state.Floor is null
                ? manifest.MinSecureVersion
                : Updates.MaxVersion(state.Floor, manifest.MinSecureVersion);
            state = state with { Floor = newFloor, LastError = null };
            state = WithStage(state, UpdateStages.Verifying, now);
            UpdateStateStore.Save(updateStatePath, state);

            state = WithStage(state, UpdateStages.Downloading, now);
            UpdateStateStore.Save(updateStatePath, state);
            await ReportStatusAsync("downloading", desired, null, force: false, cancellationToken);
            DownloadOutcome download = await DownloadArtifactAsync(manifest, desired, release, cancellationToken);
            if (download == DownloadOutcome.Bad)
            {
                await MarkBadAsync(state, desired, "artifact integrity check failed", fingerprint, now,
                    cancellationToken);
                return;
            }
            if (download == DownloadOutcome.Transient)
            {
                state = WithStage(state, UpdateStages.Idle, now) with { LastError = "download failed" };
                UpdateStateStore.Save(updateStatePath, state);
                staged = null;
                await ReportStatusAsync("available", desired, state.LastError, force: false, cancellationToken);
                logger.LogWarning("Download for {Version} failed; will retry later", desired);
                return;
            }

            state = WithStage(state, UpdateStages.Verifying, now);
            UpdateStateStore.Save(updateStatePath, state);
            await ReportStatusAsync("verifying", desired, null, force: false, cancellationToken);
            ExtractOutcome extract = ExtractAndPromote(manifest, desired, state.Current, out string? extractError);
            if (extract == ExtractOutcome.Bad)
            {
                await MarkBadAsync(state, desired, extractError ?? "invalid release archive", fingerprint, now,
                    cancellationToken);
                return;
            }
            if (extract == ExtractOutcome.Transient)
            {
                state = WithStage(state, UpdateStages.Idle, now) with { LastError = "extract failed" };
                UpdateStateStore.Save(updateStatePath, state);
                staged = null;
                await ReportStatusAsync("available", desired, state.LastError, force: false, cancellationToken);
                logger.LogWarning("Extraction for {Version} failed; will retry later", desired);
                return;
            }
            string targetDirectory = Path.Combine(versionsDirectory, desired);
            string supervisorExe = Path.Combine(targetDirectory, "supervisor", "Bykami.Booth.Supervisor.exe");
            string appExe = Path.Combine(targetDirectory, "app", "Bykami.Booth.App.exe");
            string selfTestArgs = "--self-test --root " + CommandLine.Quote(options.Root);
            if (!(await RunSelfTestAsync(supervisorExe, selfTestArgs, cancellationToken)).Ok)
            {
                await MarkBadAsync(state, desired, "supervisor self-test failed", fingerprint, now,
                    cancellationToken);
                return;
            }
            if (!(await RunSelfTestAsync(appExe, selfTestArgs, cancellationToken)).Ok)
            {
                await MarkBadAsync(state, desired, "app self-test failed", fingerprint, now, cancellationToken);
                return;
            }
            staged = new StagedUpdate(desired, fingerprint, manifest, urgent, targetDirectory);
        }
        else
        {
            manifest = staged!.Manifest;
            urgent = staged.Urgent;
        }

        now = time.GetUtcNow();
        await configFetcher.EnsureFreshAsync(host.KnownConfigVersion, now, settings.ConfigRefreshInterval,
            cancellationToken);
        BoothConfig? config = configFetcher.Current;
        TimeOnly outletLocalTime = ResolveOutletLocalTime(now, config);
        Activity activity = ResolveActivity(now);
        string minimum = host.LastMinimumVersion ?? state.Current;
        if (!Updates.IsCanonicalVersion(minimum)) minimum = state.Current;
        string planFloor = state.Floor ?? state.Current;
        UpdateAction action;
        try
        {
            action = Updates.Plan(state.Current, desired, planFloor, minimum, outletLocalTime, activity, urgent,
                badForGeneration: false, window: config?.UpdateWindow);
        }
        catch (InvalidDataException error)
        {
            logger.LogWarning("Update plan for {Version} is invalid ({Error})", desired, error.Message);
            return;
        }
        if (action == UpdateAction.Skip)
        {
            staged = null;
            if (ResetStageIfActive(state, now, out UpdateState reset))
            {
                state = reset;
                UpdateStateStore.Save(updateStatePath, state);
            }
            await ReportStatusAsync("idle", null, null, force: false, cancellationToken);
            return;
        }
        if (action == UpdateAction.Defer)
        {
            string reason = DeferReason(activity, outletLocalTime, state, minimum, urgent, config?.UpdateWindow);
            if (state.Stage != UpdateStages.AwaitingIdle)
            {
                state = WithStage(state, UpdateStages.AwaitingIdle, now);
                UpdateStateStore.Save(updateStatePath, state);
            }
            if (!(lastReportedState == "awaiting_idle" && lastReportedTarget == desired))
                logger.LogInformation("Update {Version} waiting for idle ({Reason})", desired, reason);
            await ReportStatusAsync("awaiting_idle", desired, null, force: false, cancellationToken);
            return;
        }
        await SwapAsync(state, manifest, urgent, desired, fingerprint, cancellationToken);
    }

    private async Task SwapAsync(UpdateState state, Manifest manifest, bool urgent, string desired, string fingerprint,
        CancellationToken cancellationToken)
    {
        DateTimeOffset now = time.GetUtcNow();
        string current = state.Current;
        state = state with
        {
            Pending = desired,
            Previous = current,
            Attempts = 0,
            Stage = UpdateStages.Swapping,
            Since = now,
            LastError = null
        };
        UpdateStateStore.Save(updateStatePath, state);
        await ReportStatusAsync("swapping", desired, null, force: false, cancellationToken);
        try
        {
            UpdateStateStore.Save(updateStatePath, state);
            UpdateStateStore.WriteCurrentVersion(options.UpdateRoot, desired);

            UpdateStateStore.Save(updateStatePath, state);
            UpdateLauncherIfNeeded(manifest, desired);

            UpdateStateStore.Save(updateStatePath, state);
            await SendExitAndWaitAsync(host.AppPid, cancellationToken);

            UpdateStateStore.Save(updateStatePath, state);
            string newSupervisor = Path.Combine(versionsDirectory, desired, "supervisor",
                "Bykami.Booth.Supervisor.exe");
            serviceController.ChangeImagePath(newSupervisor);

            UpdateStateStore.Save(updateStatePath, state);
            launchDetached(newSupervisor, ["--restart-service"]);
            restartTriggered = true;
            staged = null;
            logger.LogInformation("Update {Version} swapped; requested Supervisor restart", desired);
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception error)
        {
            logger.LogError("Swap to {Version} failed ({Type}: {Error}); attempting rollback",
                desired, error.GetType().Name, error.Message);
            await RollbackAsync(state, desired, "swap failed", cancellationToken);
        }
    }

    private void UpdateLauncherIfNeeded(Manifest manifest, string desired)
    {
        string rootLauncher = Path.Combine(options.UpdateRoot, "Bykami.Booth.Launcher.exe");
        string source = Path.Combine(versionsDirectory, desired, "launcher", "Bykami.Booth.Launcher.exe");
        string? existingHash = File.Exists(rootLauncher) ? Sha256File(rootLauncher) : null;
        if (string.Equals(existingHash, manifest.LauncherSha256, StringComparison.OrdinalIgnoreCase)) return;
        if (!File.Exists(source))
            throw new FileNotFoundException("launcher executable missing from the staged release");
        string oldPath = rootLauncher + ".old";
        if (File.Exists(rootLauncher))
        {
            try
            {
                if (File.Exists(oldPath)) File.Delete(oldPath);
            }
            catch (IOException)
            {
            }
            File.Move(rootLauncher, oldPath);
        }
        File.Copy(source, rootLauncher, overwrite: true);
    }

    private async Task SendExitAndWaitAsync(int? pid, CancellationToken cancellationToken)
    {
        await SendPipeAsync(new ExitMessage { Reason = ExitReason.Update }, cancellationToken);
        if (pid is not int targetPid || targetPid <= 0) return;
        if (!isProcessAlive(targetPid)) return;
        DateTimeOffset deadline = time.GetUtcNow() + settings.AppExitTimeout;
        while (isProcessAlive(targetPid))
        {
            DateTimeOffset now = time.GetUtcNow();
            if (now >= deadline)
            {
                logger.LogWarning("App pid {Pid} did not exit within {Timeout}s; killing it",
                    targetPid, settings.AppExitTimeout.TotalSeconds);
                killProcess(targetPid);
                return;
            }
            TimeSpan wait = deadline - now;
            if (settings.PollInterval > TimeSpan.Zero && wait > settings.PollInterval) wait = settings.PollInterval;
            if (wait <= TimeSpan.Zero) wait = TimeSpan.FromMilliseconds(1);
            await delay(wait, cancellationToken);
        }
    }

    private async Task<DownloadOutcome> DownloadArtifactAsync(Manifest manifest, string version, BoothRelease release,
        CancellationToken cancellationToken)
    {
        ReleaseFile file = manifest.Files[0];
        string downloadDirectory = Path.Combine(versionsDirectory, version + ".download");
        string finalPath = Path.Combine(downloadDirectory, file.Name);
        try
        {
            Directory.CreateDirectory(downloadDirectory);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            logger.LogWarning("Could not create the download directory ({Type})", error.GetType().Name);
            return DownloadOutcome.Transient;
        }
        Uri? url = SelectDownloadUri(release, file.Name);
        if (url is null)
        {
            logger.LogWarning("Release {Version} has no usable download URL", version);
            return DownloadOutcome.Transient;
        }
        int maxAttempts = Math.Max(1, settings.MaxDownloadAttempts);
        for (int attempt = 1; attempt <= maxAttempts; attempt++)
        {
            DownloadOutcome outcome = await DownloadOnceAsync(url, file, finalPath, cancellationToken);
            if (outcome != DownloadOutcome.Transient) return outcome;
            if (attempt < maxAttempts && settings.DownloadRetryDelay > TimeSpan.Zero)
            {
                try
                {
                    await delay(settings.DownloadRetryDelay, cancellationToken);
                }
                catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
                {
                    throw;
                }
            }
        }
        return DownloadOutcome.Transient;
    }

    private async Task<DownloadOutcome> DownloadOnceAsync(Uri url, ReleaseFile file, string path,
        CancellationToken cancellationToken)
    {
        long existing = 0;
        try
        {
            if (File.Exists(path))
            {
                long length = new FileInfo(path).Length;
                if (length > file.Size)
                {
                    TryDeleteFile(path);
                    length = 0;
                }
                if (length == file.Size)
                {
                    if (await FileMatchesAsync(path, file, cancellationToken)) return DownloadOutcome.Ok;
                    TryDeleteFile(path);
                    length = 0;
                }
                existing = length;
            }
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            return DownloadOutcome.Transient;
        }
        using var request = new HttpRequestMessage(HttpMethod.Get, url);
        if (existing > 0) request.Headers.Range = new RangeHeaderValue(existing, null);
        HttpResponseMessage response;
        try
        {
            response = await downloadClient.SendAsync(request, HttpCompletionOption.ResponseHeadersRead,
                cancellationToken);
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception error) when (error is HttpRequestException or IOException or OperationCanceledException)
        {
            logger.LogWarning("Release download request failed ({Type})", error.GetType().Name);
            return DownloadOutcome.Transient;
        }
        using (response)
        {
            bool append;
            if (response.StatusCode == HttpStatusCode.PartialContent && existing > 0)
            {
                append = true;
            }
            else if (response.StatusCode == HttpStatusCode.OK)
            {
                append = false;
            }
            else if (response.StatusCode == HttpStatusCode.RequestedRangeNotSatisfiable && existing > 0)
            {
                TryDeleteFile(path);
                return DownloadOutcome.Transient;
            }
            else
            {
                logger.LogWarning("Release download failed with HTTP {Status}", (int)response.StatusCode);
                return DownloadOutcome.Transient;
            }
            FileStream? output = null;
            try
            {
                output = new FileStream(path, append ? FileMode.Append : FileMode.Create,
                    FileAccess.Write, FileShare.None, 81920, FileOptions.Asynchronous);
                long allowed = file.Size - (append ? existing : 0);
                if (allowed < 0) allowed = 0;
                await using Stream input = await response.Content.ReadAsStreamAsync(cancellationToken);
                byte[] buffer = new byte[81920];
                long written = 0;
                while (true)
                {
                    int read = await input.ReadAsync(buffer, cancellationToken);
                    if (read == 0) break;
                    written += read;
                    if (written > allowed)
                    {
                        await output.DisposeAsync();
                        output = null;
                        TryDeleteFile(path);
                        return DownloadOutcome.Bad;
                    }
                    await output.WriteAsync(buffer.AsMemory(0, read), cancellationToken);
                }
                await output.FlushAsync(cancellationToken);
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception error) when (error is IOException or HttpRequestException or UnauthorizedAccessException
                or OperationCanceledException)
            {
                logger.LogWarning("Release download interrupted ({Type})", error.GetType().Name);
                return DownloadOutcome.Transient;
            }
            finally
            {
                if (output is not null) await output.DisposeAsync();
            }
        }
        long finalLength;
        try
        {
            finalLength = new FileInfo(path).Length;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            return DownloadOutcome.Transient;
        }
        if (finalLength != file.Size || !await FileMatchesAsync(path, file, cancellationToken))
        {
            TryDeleteFile(path);
            return DownloadOutcome.Bad;
        }
        return DownloadOutcome.Ok;
    }

    private static async Task<bool> FileMatchesAsync(string path, ReleaseFile file, CancellationToken cancellationToken)
    {
        try
        {
            await using var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read);
            byte[] hash = await SHA256.HashDataAsync(stream, cancellationToken);
            return string.Equals(Convert.ToHexStringLower(hash), file.Sha256, StringComparison.Ordinal);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            return false;
        }
    }

    private static Uri? SelectDownloadUri(BoothRelease release, string expectedFileName)
    {
        Uri? fallback = null;
        foreach (string? raw in release.Urls ?? [])
        {
            if (string.IsNullOrWhiteSpace(raw)) continue;
            if (!Uri.TryCreate(raw, UriKind.Absolute, out Uri? uri) ||
                uri.Scheme is not ("http" or "https") || !string.IsNullOrEmpty(uri.UserInfo)) continue;
            if (uri.AbsolutePath.EndsWith("/" + expectedFileName, StringComparison.Ordinal)) return uri;
            fallback ??= uri;
        }
        return fallback;
    }

    private ExtractOutcome ExtractAndPromote(Manifest manifest, string version, string currentVersion,
        out string? reason)
    {
        reason = null;
        string staging = Path.Combine(versionsDirectory, version + ".staging");
        string target = Path.Combine(versionsDirectory, version);
        string zipPath = Path.Combine(versionsDirectory, version + ".download", manifest.Files[0].Name);
        try
        {
            if (Directory.Exists(staging)) Directory.Delete(staging, recursive: true);
            Directory.CreateDirectory(staging);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            reason = "staging directory unavailable";
            return ExtractOutcome.Transient;
        }
        try
        {
            using ZipArchive archive = ZipFile.OpenRead(zipPath);
            ExtractArchive(archive, staging);
        }
        catch (UnsafeArchiveException)
        {
            CleanupDirectory(staging);
            reason = "unsafe archive entry";
            return ExtractOutcome.Bad;
        }
        catch (InvalidDataException)
        {
            CleanupDirectory(staging);
            reason = "invalid archive";
            return ExtractOutcome.Bad;
        }
        catch (Exception error) when (error is ArgumentException or PathTooLongException)
        {
            CleanupDirectory(staging);
            reason = "invalid archive";
            return ExtractOutcome.Bad;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or NotSupportedException)
        {
            CleanupDirectory(staging);
            reason = "extract failed";
            return ExtractOutcome.Transient;
        }
        if (!File.Exists(Path.Combine(staging, "app", "Bykami.Booth.App.exe")) ||
            !File.Exists(Path.Combine(staging, "supervisor", "Bykami.Booth.Supervisor.exe")) ||
            !File.Exists(Path.Combine(staging, "launcher", "Bykami.Booth.Launcher.exe")))
        {
            CleanupDirectory(staging);
            reason = "archive layout invalid";
            return ExtractOutcome.Bad;
        }
        if (string.Equals(version, currentVersion, StringComparison.Ordinal))
        {
            CleanupDirectory(staging);
            logger.LogWarning("Refusing to replace the current version directory for {Version}", version);
            reason = "current version protected";
            return ExtractOutcome.Transient;
        }
        try
        {
            Directory.CreateDirectory(versionsDirectory);
            if (Directory.Exists(target))
            {
                string backup = Path.Combine(versionsDirectory, version + ".old-" + Guid.NewGuid().ToString("N"));
                Directory.Move(target, backup);
                try
                {
                    Directory.Move(staging, target);
                }
                catch
                {
                    try
                    {
                        Directory.Move(backup, target);
                    }
                    catch (Exception restore) when (restore is IOException or UnauthorizedAccessException)
                    {
                    }
                    throw;
                }
                CleanupDirectory(backup);
            }
            else
            {
                Directory.Move(staging, target);
            }
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            CleanupDirectory(staging);
            reason = "promote failed";
            return ExtractOutcome.Transient;
        }
        CleanupDirectory(Path.Combine(versionsDirectory, version + ".download"));
        return ExtractOutcome.Ok;
    }

    private static void ExtractArchive(ZipArchive archive, string stagingRoot)
    {
        string root = Path.TrimEndingDirectorySeparator(Path.GetFullPath(stagingRoot));
        string rootWithSeparator = root + Path.DirectorySeparatorChar;
        StringComparison comparison = OperatingSystem.IsWindows()
            ? StringComparison.OrdinalIgnoreCase
            : StringComparison.Ordinal;
        var seen = new HashSet<string>(OperatingSystem.IsWindows()
            ? StringComparer.OrdinalIgnoreCase
            : StringComparer.Ordinal);
        var entries = new List<(ZipArchiveEntry Entry, string Destination, bool Directory)>();
        foreach (ZipArchiveEntry entry in archive.Entries)
        {
            string name = entry.FullName;
            if (string.IsNullOrEmpty(name)) throw new UnsafeArchiveException("empty entry name");
            string normalized = name.Replace('\\', '/');
            if (normalized.StartsWith('/') ||
                (normalized.Length > 2 && normalized[1] == ':' && char.IsAsciiLetter(normalized[0])))
                throw new UnsafeArchiveException("rooted entry");
            bool isDirectory = normalized.EndsWith('/');
            string trimmed = isDirectory ? normalized[..^1] : normalized;
            if (trimmed.Length == 0) throw new UnsafeArchiveException("empty entry name");
            string[] segments = trimmed.Split('/');
            foreach (string segment in segments)
            {
                if (segment.Length == 0 || segment is "." or ".." || segment.Contains(':') ||
                    segment.Contains('\0'))
                    throw new UnsafeArchiveException("unsafe entry segment");
            }
            if (!seen.Add(trimmed)) throw new InvalidDataException("duplicate archive entry");
            string destination = Path.GetFullPath(Path.Combine(root, string.Join(Path.DirectorySeparatorChar, segments)));
            if (!destination.StartsWith(rootWithSeparator, comparison))
                throw new UnsafeArchiveException("entry escapes staging directory");
            entries.Add((entry, destination, isDirectory));
        }
        foreach ((ZipArchiveEntry entry, string destination, bool isDirectory) in entries)
        {
            if (isDirectory)
            {
                Directory.CreateDirectory(destination);
                continue;
            }
            Directory.CreateDirectory(Path.GetDirectoryName(destination)!);
            using Stream input = entry.Open();
            using var output = new FileStream(destination, FileMode.CreateNew, FileAccess.Write, FileShare.None);
            input.CopyTo(output);
        }
    }

    private static bool LayoutExists(string directory)
    {
        return File.Exists(Path.Combine(directory, "app", "Bykami.Booth.App.exe")) &&
            File.Exists(Path.Combine(directory, "supervisor", "Bykami.Booth.Supervisor.exe")) &&
            File.Exists(Path.Combine(directory, "launcher", "Bykami.Booth.Launcher.exe"));
    }

    private async Task<SelfTestResult> RunSelfTestAsync(string executablePath, string arguments,
        CancellationToken cancellationToken)
    {
        try
        {
            SelfTestResult result = await selfTestRunner(executablePath, arguments, settings.SelfTestTimeout);
            return result ?? new SelfTestResult(false, -1, "runner failed");
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception error)
        {
            logger.LogWarning("Self-test could not run ({Type})", error.GetType().Name);
            return new SelfTestResult(false, -1, "runner failed");
        }
    }

    private bool TryVerifyRelease(BoothRelease release, string desiredVersion, out Manifest manifest,
        out string error)
    {
        manifest = null!;
        error = "";
        try
        {
            byte[] manifestBytes = Convert.FromBase64String(release.ManifestB64 ?? "");
            manifest = Updates.Verify(manifestBytes, release.SignatureB64 ?? "", releaseKey!, desiredVersion);
            return true;
        }
        catch (Exception exception) when (exception is CryptographicException or InvalidDataException
            or FormatException or JsonException or ArgumentException or NotSupportedException)
        {
            error = "manifest verification failed";
            logger.LogWarning("Release {Version} failed verification ({Type})", desiredVersion,
                exception.GetType().Name);
            return false;
        }
    }

    private bool EnsureReleaseKey()
    {
        if (keyInitialized) return releaseKey is not null;
        keyInitialized = true;
        if (string.IsNullOrWhiteSpace(keyPem))
        {
            logger.LogWarning("Release public key is not configured; booth updates are disabled");
            return false;
        }
        try
        {
            ECDsa key = ECDsa.Create();
            key.ImportFromPem(keyPem);
            ECParameters parameters = key.ExportParameters(false);
            if (parameters.Curve.Oid.Value != ECCurve.NamedCurves.nistP256.Oid.Value)
            {
                key.Dispose();
                logger.LogWarning("Release public key is not an ECDSA P-256 key; booth updates are disabled");
                return false;
            }
            releaseKey = key;
            return true;
        }
        catch (Exception error) when (error is CryptographicException or ArgumentException or FormatException
            or NotSupportedException)
        {
            logger.LogWarning("Release public key is invalid; booth updates are disabled");
            return false;
        }
    }

    private static string ReleaseFingerprint(BoothRelease release)
    {
        string material = string.Join('\n',
            release.Version ?? "", release.ManifestB64 ?? "", release.SignatureB64 ?? "",
            release.Urgent ? "1" : "0", string.Join('\n', release.Urls ?? []));
        return Convert.ToHexStringLower(SHA256.HashData(Encoding.UTF8.GetBytes(material)));
    }

    private async Task<UpdateState> MarkBadAsync(UpdateState state, string version, string reason,
        string fingerprint, DateTimeOffset now, CancellationToken cancellationToken)
    {
        IReadOnlyList<string> bad = state.Bad.Contains(version) ? state.Bad : [.. state.Bad, version];
        UpdateState next = state with
        {
            Bad = bad,
            Pending = null,
            LastError = reason,
            Stage = UpdateStages.Idle,
            Since = now
        };
        UpdateStateStore.Save(updateStatePath, next);
        badGenerationVersion = version;
        badGenerationFingerprint = fingerprint;
        staged = null;
        logger.LogWarning("Update {Version} marked bad: {Reason}", version, reason);
        await ReportStatusAsync("idle", null, reason, force: false, cancellationToken);
        return next;
    }

    private Activity ResolveActivity(DateTimeOffset now)
    {
        Activity activity = host.GetActivity(now);
        if (activity.AppResponding) return activity;
        LiveSessionProbeResult probe = liveSessionChecker(Path.Combine(options.Root, "booth.db"));
        return probe switch
        {
            LiveSessionProbeResult.Live => activity with { LiveSession = true },
            LiveSessionProbeResult.None => new Activity(false, false, false, false, TimeSpan.Zero),
            _ => activity with { LiveSession = null, PrintPending = false, Capturing = false }
        };
    }

    private TimeOnly ResolveOutletLocalTime(DateTimeOffset now, BoothConfig? config)
    {
        string? zoneId = config?.Outlet?.Timezone;
        if (string.IsNullOrWhiteSpace(zoneId)) zoneId = host.OutletTimezone;
        TimeZoneInfo zone;
        if (string.IsNullOrWhiteSpace(zoneId))
        {
            zone = TimeZoneInfo.Local;
        }
        else
        {
            try
            {
                zone = TimeZoneInfo.FindSystemTimeZoneById(zoneId);
            }
            catch (Exception error) when (error is TimeZoneNotFoundException or InvalidTimeZoneException)
            {
                if (!string.Equals(warnedZone, zoneId, StringComparison.Ordinal))
                {
                    warnedZone = zoneId;
                    logger.LogWarning("Unknown outlet timezone; using the local timezone");
                }
                zone = TimeZoneInfo.Local;
            }
        }
        return TimeOnly.FromDateTime(TimeZoneInfo.ConvertTime(now, zone).DateTime);
    }

    private static string DeferReason(Activity activity, TimeOnly outletLocalTime, UpdateState state,
        string minimum, bool urgent, UpdateWindow? window)
    {
        if (activity.LiveSession != false)
            return activity.AppResponding ? "live session" : "live session or unknown app state";
        if (activity.PrintPending) return "print pending";
        if (activity.Capturing) return "capture in progress";
        if (activity.AppResponding && activity.Attract < TimeSpan.FromSeconds(30)) return "attract grace";
        bool inWindow = window is null
            ? outletLocalTime.IsBetween(new(22, 30), new(9, 30))
            : window.Contains(outletLocalTime);
        if (!urgent && !Updates.IsBelow(state.Current, minimum) && !inWindow) return "outside update window";
        return "waiting for idle";
    }

    private async Task ReportStatusAsync(string status, string? target, string? error, bool force,
        CancellationToken cancellationToken)
    {
        host.SetUpdateStatus(status, target, error);
        if (!force && lastReportedState == status && lastReportedTarget == target &&
            lastReportedError == error) return;
        lastReportedState = status;
        lastReportedTarget = target;
        lastReportedError = error;
        await SendPipeAsync(new UpdateStatusMessage { State = status, Target = target }, cancellationToken);
        logger.LogInformation("Update state {State} target {Target}", status, target ?? "-");
    }

    private async Task<bool> SendPipeAsync(PipeMessage message, CancellationToken cancellationToken)
    {
        try
        {
            return await pipe.SendAsync(message, cancellationToken);
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception error) when (error is IOException or InvalidOperationException or ObjectDisposedException)
        {
            return false;
        }
    }

    private UpdateState? LoadState(DateTimeOffset now, bool create)
    {
        try
        {
            if (!File.Exists(updateStatePath))
            {
                if (!create) return null;
                string current = ResolveInitialCurrentVersion();
                var initial = new UpdateState
                {
                    Current = current,
                    Previous = null,
                    Pending = null,
                    Attempts = 0,
                    Bad = [],
                    Floor = current,
                    Stage = UpdateStages.Idle,
                    Since = now,
                    LastError = null
                };
                UpdateStateStore.Save(updateStatePath, initial);
                logger.LogInformation("Initialized update state at version {Version}", current);
                return initial;
            }
            return UpdateStateStore.Load(updateStatePath);
        }
        catch (InvalidDataException error)
        {
            logger.LogError("Update state is invalid; updates are disabled ({Error})", error.Message);
            return null;
        }
        catch (IOException error)
        {
            logger.LogError("Could not read update state ({Error})", error.Message);
            return null;
        }
        catch (UnauthorizedAccessException error)
        {
            logger.LogError("Could not read update state ({Error})", error.Message);
            return null;
        }
    }

    private string TryReadPointer()
    {
        try
        {
            return UpdateStateStore.ReadCurrentVersion(options.UpdateRoot) ?? "";
        }
        catch (InvalidDataException error)
        {
            logger.LogWarning("Current version pointer is invalid ({Error})", error.Message);
            return "";
        }
    }

    private string ResolveInitialCurrentVersion()
    {
        try
        {
            string? pointer = UpdateStateStore.ReadCurrentVersion(options.UpdateRoot);
            if (pointer is not null) return pointer;
        }
        catch (InvalidDataException error)
        {
            logger.LogWarning("Current version pointer is invalid; using the Supervisor version ({Error})",
                error.Message);
        }
        return Updates.IsCanonicalVersion(options.SupervisorVersion)
            ? options.SupervisorVersion
            : "0.0.0";
    }

    private static bool ResetStageIfActive(UpdateState state, DateTimeOffset now, out UpdateState reset)
    {
        if (state.Stage is UpdateStages.Downloading or UpdateStages.Verifying or UpdateStages.AwaitingIdle)
        {
            reset = state with { Stage = UpdateStages.Idle, Since = now };
            return true;
        }
        reset = state;
        return false;
    }

    private static UpdateState WithStage(UpdateState state, string stage, DateTimeOffset now)
        => state.Stage == stage ? state : state with { Stage = stage, Since = now };

    private static string? Sha256File(string path)
    {
        try
        {
            using FileStream stream = File.OpenRead(path);
            return Convert.ToHexStringLower(SHA256.HashData(stream));
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            return null;
        }
    }

    private static bool DefaultIsProcessAlive(int pid)
    {
        try
        {
            using Process process = Process.GetProcessById(pid);
            return !process.HasExited;
        }
        catch (Exception error) when (error is ArgumentException or InvalidOperationException
            or NotSupportedException or Win32Exception)
        {
            return false;
        }
    }

    private static void TryDeleteFile(string path)
    {
        try
        {
            if (File.Exists(path)) File.Delete(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
        }
    }

    private static void CleanupDirectory(string path)
    {
        try
        {
            if (Directory.Exists(path)) Directory.Delete(path, recursive: true);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
        }
    }
}
