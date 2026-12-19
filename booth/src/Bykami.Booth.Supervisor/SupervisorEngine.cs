using System.IO.Pipes;
using System.Security.Cryptography;
using System.Threading.Channels;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Protocol;
using Microsoft.Extensions.Hosting;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Logging.Abstractions;

namespace Bykami.Booth.Supervisor;

public sealed class SupervisorEngine : IHostedService
{
    private readonly SupervisorOptions options;
    private readonly ICredentialStore credentialStore;
    private readonly ILogger logger;
    private readonly TimeProvider time;
    private readonly SupervisorState state;
    private readonly PipeServer pipeServer;
    private readonly BoothApiClient api;
    private readonly Updater updater;
    private readonly Channel<bool> wake = Channel.CreateBounded<bool>(new BoundedChannelOptions(1)
    {
        FullMode = BoundedChannelFullMode.DropWrite,
        SingleReader = true,
        SingleWriter = false
    });
    private readonly CancellationTokenSource stopping = new();
    private Task[] tasks = [];
    private long startedAt;
    private bool started;
    private int processedMessages;

    public SupervisorEngine(SupervisorOptions options, ICredentialStore credentialStore,
        HttpMessageHandler apiHandler, ILoggerFactory? loggerFactory = null, TimeProvider? timeProvider = null,
        UpdaterDependencies? updaterDependencies = null)
    {
        ArgumentNullException.ThrowIfNull(options);
        ArgumentNullException.ThrowIfNull(credentialStore);
        ArgumentNullException.ThrowIfNull(apiHandler);
        this.options = options;
        this.credentialStore = credentialStore;
        this.time = timeProvider ?? TimeProvider.System;
        loggerFactory ??= NullLoggerFactory.Instance;
        logger = loggerFactory.CreateLogger("Bykami.Booth.Supervisor");
        state = new SupervisorState(options, this.time, logger);
        pipeServer = new PipeServer(options, state, HandleMessageAsync, logger);
        api = new BoothApiClient(apiHandler, new BoothApiOptions
        {
            BaseUrl = options.ApiBaseUrl,
            Version = options.SupervisorVersion,
            Component = BoothComponent.Supervisor,
            TokenProvider = () => state.Credential?.Token
        });
        UpdaterDependencies dependencies = updaterDependencies ?? new UpdaterDependencies();
        if (dependencies.DownloadClient is null && dependencies.DownloadHandler is null)
            dependencies = dependencies with { DownloadHandler = apiHandler };
        updater = new Updater(options, state, api,
            loggerFactory.CreateLogger("Bykami.Booth.Supervisor.Updater"), dependencies, this.time);
    }

    public Task StartAsync(CancellationToken cancellationToken)
    {
        if (started) throw new InvalidOperationException("Supervisor is already started.");
        started = true;
        Directory.CreateDirectory(options.Root);
        try
        {
            BoothCredential? loaded = credentialStore.Load();
            if (loaded is not null)
            {
                state.SetCredential(loaded);
                logger.LogInformation("Loaded credential for booth {BoothId}", loaded.BoothId);
            }
            else
            {
                logger.LogInformation("No booth credential; waiting for enrollment");
            }
        }
        catch (Exception error)
        {
            logger.LogError(error, "Could not load the booth credential");
        }
        startedAt = time.GetTimestamp();
        CancellationToken token = stopping.Token;
        tasks =
        [
            Task.Run(() => pipeServer.RunAsync(token)),
            Task.Run(() => RunHeartbeatLoopAsync(token)),
            Task.Run(() => RunWatchdogLoopAsync(token)),
            Task.Run(() => updater.RunAsync(token))
        ];
        return Task.CompletedTask;
    }

    public async Task StopAsync(CancellationToken cancellationToken)
    {
        if (!started) return;
        started = false;
        try
        {
            PipeConnection? connection = state.ExitConnection;
            if (connection is not null)
            {
                bool sent = false;
                try
                {
                    sent = await connection.SendAsync(new ExitMessage { Reason = ExitReason.Restart }, cancellationToken);
                }
                catch (OperationCanceledException)
                {
                }
                if (sent && options.ExitGrace > TimeSpan.Zero)
                {
                    try
                    {
                        await connection.Closed.WaitAsync(options.ExitGrace, cancellationToken);
                    }
                    catch (TimeoutException)
                    {
                    }
                    catch (OperationCanceledException)
                    {
                    }
                }
            }
        }
        finally
        {
            stopping.Cancel();
            try
            {
                await Task.WhenAll(tasks).WaitAsync(TimeSpan.FromSeconds(10), CancellationToken.None);
            }
            catch (TimeoutException)
            {
                logger.LogWarning("Background tasks did not stop within the shutdown timeout");
            }
            catch (OperationCanceledException)
            {
            }
            catch (Exception error)
            {
                logger.LogError(error, "A background task failed during shutdown");
            }
            stopping.Dispose();
        }
    }

    public void RequestHeartbeat() => wake.Writer.TryWrite(true);

    internal int ProcessedMessages => Volatile.Read(ref processedMessages);

    internal bool HasClient => state.HasClient;

    internal async Task WaitForProcessedAsync(int count, TimeSpan timeout)
    {
        DateTime deadline = DateTime.UtcNow + timeout;
        while (Volatile.Read(ref processedMessages) < count)
        {
            if (DateTime.UtcNow >= deadline)
                throw new TimeoutException($"Timed out waiting for {count} processed pipe messages");
            await Task.Delay(5);
        }
    }

    private async Task HandleMessageAsync(PipeConnection connection, PipeMessage message)
    {
        try
        {
            CancellationToken token = stopping.Token;
            switch (message)
            {
                case HelloMessage hello:
                    await SendOutboundAsync(state.HandleHello(connection, hello), token);
                    break;
                case StatusMessage status:
                    await SendOutboundAsync(state.HandleStatus(connection, status), token);
                    break;
                case AckMessage ack:
                    state.HandleAck(connection, ack);
                    break;
                case EnrollMessage enroll:
                    _ = HandleEnrollAsync(connection, enroll, token);
                    break;
                default:
                    logger.LogDebug("Ignored unexpected pipe message {Type}", message.GetType().Name);
                    break;
            }
        }
        finally
        {
            Interlocked.Increment(ref processedMessages);
        }
    }

    private async Task HandleEnrollAsync(PipeConnection connection, EnrollMessage enroll, CancellationToken cancellationToken)
    {
        try
        {
            BoothEnrollment enrollment = await api.EnrollAsync(enroll.Code, SupervisorInfo.Machine(options), cancellationToken);
            var credential = new BoothCredential(
                enrollment.BoothId,
                enrollment.Token,
                new CredentialOutlet(enrollment.Outlet.Id, enrollment.Outlet.Code, enrollment.Outlet.Timezone),
                time.GetUtcNow());
            try
            {
                credentialStore.Save(credential);
            }
            catch (Exception error)
            {
                logger.LogError(error, "Could not store credential for booth {BoothId}", enrollment.BoothId);
                await TrySendAsync(connection,
                    new EnrollResultMessage { Ok = false, Error = "credential store failed" }, cancellationToken);
                return;
            }
            state.SetCredential(credential);
            logger.LogInformation("Enrolled booth {BoothId} at outlet {OutletCode}", enrollment.BoothId, enrollment.Outlet.Code);
            await TrySendAsync(connection,
                new EnrollResultMessage { Ok = true, BoothId = enrollment.BoothId, Outlet = enrollment.Outlet },
                cancellationToken);
            RequestHeartbeat();
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
        }
        catch (Exception error)
        {
            string message = EnrollError(error);
            if (error is BoothApiException or BoothApiTransportException or BoothApiProtocolException)
                logger.LogWarning("Enrollment failed: {Error}", message);
            else
                logger.LogWarning(error, "Enrollment failed");
            await TrySendAsync(connection,
                new EnrollResultMessage { Ok = false, Error = message }, cancellationToken);
        }
    }

    private static string EnrollError(Exception error) => error switch
    {
        BoothApiException api => api.Error,
        BoothApiTransportException transport => transport.Message,
        BoothApiProtocolException protocol => protocol.Message,
        _ => "enrollment failed"
    };

    private async Task<bool> TrySendAsync(PipeConnection connection, PipeMessage message, CancellationToken cancellationToken)
    {
        try
        {
            return await connection.SendAsync(message, cancellationToken);
        }
        catch (OperationCanceledException)
        {
            return false;
        }
        catch (Exception error) when (error is IOException or ObjectDisposedException or InvalidOperationException)
        {
            return false;
        }
    }

    private async Task SendOutboundAsync(IReadOnlyList<Outbound> messages, CancellationToken cancellationToken)
    {
        bool failed = false;
        foreach (Outbound outbound in messages)
        {
            bool sent = false;
            if (!failed)
            {
                try
                {
                    sent = await outbound.Connection.SendAsync(outbound.Message, cancellationToken);
                }
                catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
                {
                    sent = false;
                }
                catch (Exception error) when (error is IOException or ObjectDisposedException or InvalidOperationException)
                {
                    sent = false;
                }
                if (!sent)
                {
                    failed = true;
                    logger.LogWarning("Could not deliver {Type} to the pipe client", outbound.Message.GetType().Name);
                }
            }
            outbound.Completed?.Invoke(sent);
        }
    }

    private async Task RunHeartbeatLoopAsync(CancellationToken cancellationToken)
    {
        int failures = 0;
        TimeSpan responseInterval = options.HeartbeatDefaultInterval;
        TimeSpan nextDelay = TimeSpan.Zero;
        bool scheduled = false;
        while (!cancellationToken.IsCancellationRequested)
        {
            try
            {
                if (state.Credential is null)
                {
                    scheduled = false;
                    await WaitForWakeAsync(null, cancellationToken);
                    continue;
                }
                if (scheduled && nextDelay > TimeSpan.Zero)
                {
                    await WaitForWakeAsync(nextDelay, cancellationToken);
                }
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
                break;
            }
            if (cancellationToken.IsCancellationRequested) break;
            if (state.Credential is null)
            {
                scheduled = false;
                continue;
            }
            (bool success, TimeSpan? interval) = await RunHeartbeatOnceAsync(cancellationToken);
            if (cancellationToken.IsCancellationRequested) break;
            if (success)
            {
                failures = 0;
                if (interval is { } returned) responseInterval = returned;
                nextDelay = HeartbeatTiming.NextDelay(0, responseInterval, options);
            }
            else
            {
                failures++;
                nextDelay = HeartbeatTiming.NextDelay(failures, responseInterval, options);
            }
            scheduled = true;
        }
    }

    private async Task<(bool Success, TimeSpan? Interval)> RunHeartbeatOnceAsync(CancellationToken cancellationToken)
    {
        try
        {
            DateTimeOffset now = time.GetUtcNow();
            long uptime = (long)Math.Max(0, time.GetElapsedTime(startedAt).TotalSeconds);
            string windowsBuild = (options.WindowsBuildProvider ?? SupervisorInfo.WindowsBuild)();
            long diskFreeGb = SupervisorInfo.DiskFreeGb(options);
            HeartbeatSnapshot snapshot = state.BuildHeartbeat(now, uptime, options.SupervisorVersion,
                options.LauncherVersion, windowsBuild, diskFreeGb);
            HeartbeatResponse response = await api.HeartbeatAsync(snapshot.Payload, cancellationToken);
            state.MarkHeartbeatSuccess(snapshot.AckCount, snapshot.InventoryHashSent);
            await ProcessHeartbeatResponseAsync(response, cancellationToken);
            logger.LogInformation("Heartbeat accepted: app={State} config={Config} acks={Acks}",
                snapshot.Payload.App.State, response.ConfigVersion, snapshot.AckCount);
            TimeSpan interval = response.HeartbeatIntervalS is > 0
                ? TimeSpan.FromSeconds(response.HeartbeatIntervalS.Value)
                : options.HeartbeatDefaultInterval;
            return (true, interval);
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (BoothUpgradeRequiredException error)
        {
            state.MarkUpgradeRequired();
            logger.LogWarning("Heartbeat requires an upgrade: {Error} ({Code})", error.Error, error.Code);
            return (false, null);
        }
        catch (BoothApiException error)
        {
            logger.LogWarning("Heartbeat failed: HTTP {Status} {Error} ({Code})",
                (int)error.StatusCode, error.Error, error.Code);
            return (false, null);
        }
        catch (BoothApiTransportException error)
        {
            logger.LogWarning("Heartbeat transport failed (timed out: {TimedOut}): {Message}",
                error.TimedOut, error.Message);
            return (false, null);
        }
        catch (BoothApiProtocolException error)
        {
            logger.LogError(error, "Heartbeat response was invalid");
            return (false, null);
        }
        catch (Exception error)
        {
            logger.LogError(error, "Heartbeat failed");
            return (false, null);
        }
    }

    private async Task ProcessHeartbeatResponseAsync(HeartbeatResponse response, CancellationToken cancellationToken)
    {
        DateTimeOffset now = time.GetUtcNow();
        if (response.ServerTime is { } serverTime)
        {
            TimeSpan skew = now - serverTime;
            if (skew.Duration() > options.SkewWarning)
                logger.LogWarning("Server time skew {SkewSeconds:F0}s exceeds {LimitSeconds:F0}s",
                    skew.TotalSeconds, options.SkewWarning.TotalSeconds);
        }
        if (SupervisorInfo.IsVersionBelow(options.SupervisorVersion, response.MinVersion))
            logger.LogWarning("Supervisor version {Current} is below the API min_version {Minimum}",
                options.SupervisorVersion, response.MinVersion);
        IReadOnlyList<Outbound> outbound = state.ApplyHeartbeatResponse(response, now);
        await SendOutboundAsync(outbound, cancellationToken);
    }

    private async Task RunWatchdogLoopAsync(CancellationToken cancellationToken)
    {
        while (!cancellationToken.IsCancellationRequested)
        {
            try
            {
                await Task.Delay(options.WatchdogInterval, time, cancellationToken);
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
                break;
            }
            WatchdogCandidate? candidate = state.WatchdogCandidate(time.GetUtcNow());
            if (candidate is null) continue;
            bool killed = SupervisorInfo.TryKillProcess(candidate.Pid, out string error);
            state.MarkWatchdogKilled(candidate.Connection);
            double elapsed = (time.GetUtcNow() - candidate.Baseline).TotalSeconds;
            if (killed)
                logger.LogWarning("Watchdog killed app pid {Pid} after {Elapsed:F1}s without a status",
                    candidate.Pid, elapsed);
            else
                logger.LogWarning("Watchdog marked app pid {Pid} down after {Elapsed:F1}s without a status ({Error})",
                    candidate.Pid, elapsed, error);
            RequestHeartbeat();
        }
    }

    private async Task WaitForWakeAsync(TimeSpan? timeout, CancellationToken cancellationToken)
    {
        if (timeout is null)
        {
            await wake.Reader.WaitToReadAsync(cancellationToken);
            DrainWake();
            return;
        }
        using var linked = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken);
        Task<bool> waitTask = wake.Reader.WaitToReadAsync(linked.Token).AsTask();
        Task delayTask = Task.Delay(timeout.Value, time, cancellationToken);
        Task winner = await Task.WhenAny(waitTask, delayTask);
        linked.Cancel();
        if (winner == waitTask)
        {
            try { await waitTask; } catch (OperationCanceledException) { }
            DrainWake();
            return;
        }
        try { await waitTask; } catch (OperationCanceledException) { }
        cancellationToken.ThrowIfCancellationRequested();
        if (wake.Reader.TryRead(out _))
        {
            DrainWake();
            return;
        }
        await delayTask;
    }

    private void DrainWake()
    {
        while (wake.Reader.TryRead(out _))
        {
        }
    }
}
