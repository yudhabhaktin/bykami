using System.Text.Json;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Protocol;
using Microsoft.Extensions.Logging;
using Activity = Bykami.Booth.Core.Activity;

namespace Bykami.Booth.Supervisor;

internal sealed record Outbound(PipeConnection Connection, PipeMessage Message, Action<bool>? Completed = null);

internal sealed record WatchdogCandidate(PipeConnection Connection, int Pid, DateTimeOffset Baseline);

internal sealed record HeartbeatSnapshot(HeartbeatRequest Payload, int AckCount, string? InventoryHashSent);

internal sealed class SupervisorState : IUpdaterHost
{
    private static readonly JsonElement EmptyObject = JsonDocument.Parse("{}").RootElement.Clone();

    private readonly object gate = new();
    private readonly SupervisorOptions options;
    private readonly TimeProvider time;
    private readonly ILogger logger;

    private BoothCredential? credential;
    private ClientState? client;
    private string lastAppVersion = "unknown";
    private int lastAppliedConfigVersion;
    private DateTimeOffset? lastStatusAt;
    private int? knownCloudConfigVersion;
    private string? desiredReleaseVersion;
    private BoothRelease? desiredRelease;
    private string? lastMinimumVersion;
    private bool upgradeRequired;
    private string? lastSentInventoryHash;
    private string? updaterState;
    private string? updaterTarget;
    private string? updaterError;
    private long appHelloCount;
    private long watchdogKillCount;
    private readonly List<HeartbeatAck> pendingAcks = [];
    private readonly List<QueuedCommand> pendingCommands = [];
    private readonly HashSet<string> seenCommandIds = new(StringComparer.Ordinal);
    private readonly HashSet<string> deliveredCommandIds = new(StringComparer.Ordinal);
    private readonly HashSet<string> ackedCommandIds = new(StringComparer.Ordinal);

    public SupervisorState(SupervisorOptions options, TimeProvider time, ILogger logger)
    {
        this.options = options;
        this.time = time;
        this.logger = logger;
    }

    public BoothCredential? Credential
    {
        get { lock (gate) return credential; }
    }

    public string? LastMinimumVersion
    {
        get { lock (gate) return lastMinimumVersion; }
    }

    public BoothRelease? DesiredRelease
    {
        get { lock (gate) return desiredRelease; }
    }

    public int? KnownConfigVersion
    {
        get { lock (gate) return knownCloudConfigVersion; }
    }

    public string? OutletTimezone
    {
        get { lock (gate) return credential?.Outlet.Timezone; }
    }

    public int? AppPid
    {
        get
        {
            lock (gate)
            {
                if (client is not { Hello: not null } c) return null;
                int pid = c.Hello.Pid > 0 ? c.Hello.Pid : c.Connection.ProcessId;
                return pid > 0 ? pid : null;
            }
        }
    }

    public long AppHelloCount
    {
        get { lock (gate) return appHelloCount; }
    }

    public long WatchdogKillCount
    {
        get { lock (gate) return watchdogKillCount; }
    }

    public PipeConnection? ActiveConnection
    {
        get
        {
            lock (gate)
                return client is { Hello: not null, Killed: false } c ? c.Connection : null;
        }
    }

    public bool UpgradeRequired
    {
        get { lock (gate) return upgradeRequired; }
    }

    public bool HasClient
    {
        get { lock (gate) return client is not null; }
    }

    public void SetCredential(BoothCredential value)
    {
        lock (gate) credential = value;
    }

    public void SetUpdateStatus(string state, string? target, string? error)
    {
        lock (gate)
        {
            updaterState = state;
            updaterTarget = target;
            updaterError = error;
        }
    }

    public void MarkUpdateStatusDelivered(string state, string? target)
    {
        lock (gate)
        {
            if (client is not { } c) return;
            c.LastUpdateState = state;
            c.LastUpdateTarget = target;
        }
    }

    public void Attach(PipeConnection connection)
    {
        lock (gate)
        {
            client = new ClientState(connection, time.GetUtcNow());
        }
    }

    public void Detach(PipeConnection connection)
    {
        lock (gate)
        {
            if (client?.Connection == connection) client = null;
        }
    }

    public PipeConnection? ExitConnection
    {
        get
        {
            lock (gate)
                return client is { Hello: not null, Killed: false } c ? c.Connection : null;
        }
    }

    public IReadOnlyList<Outbound> HandleHello(PipeConnection connection, HelloMessage hello)
    {
        lock (gate)
        {
            if (client?.Connection != connection) return [];
            var c = client;
            c.Hello = hello;
            c.HelloAt = time.GetUtcNow();
            c.ReadySince = c.HelloAt;
            c.Status = null;
            c.LastStatusAt = null;
            c.Killed = false;
            c.LastSignalledConfigVersion = null;
            c.LastUpdateState = null;
            c.LastUpdateTarget = null;
            lastAppVersion = hello.Version;
            appHelloCount++;
            if (connection.ProcessId != 0 && hello.Pid != connection.ProcessId)
                logger.LogWarning("Hello pid {HelloPid} differs from pipe client pid {ClientPid}",
                    hello.Pid, connection.ProcessId);
            return PlanReadyLocked(c);
        }
    }

    public IReadOnlyList<Outbound> HandleStatus(PipeConnection connection, StatusMessage status)
    {
        lock (gate)
        {
            if (client?.Connection != connection) return [];
            var c = client;
            if (c.Killed) return [];
            c.Status = status;
            c.LastStatusAt = time.GetUtcNow();
            lastStatusAt = c.LastStatusAt;
            lastAppliedConfigVersion = status.ConfigVersion;
            c.ReadySince = IsReadyStatus(status) ? c.ReadySince ?? c.LastStatusAt : null;
            return PlanReadyLocked(c);
        }
    }

    public void HandleAck(PipeConnection connection, AckMessage ack)
    {
        lock (gate)
        {
            if (client?.Connection != connection) return;
            pendingAcks.Add(new HeartbeatAck(ack.Id, ack.Status, ack.Detail));
            ackedCommandIds.Add(ack.Id);
            pendingCommands.RemoveAll(queued => queued.Command.Id == ack.Id);
        }
    }

    public HeartbeatSnapshot BuildHeartbeat(DateTimeOffset now, long uptimeSeconds, string supervisorVersion,
        string launcherVersion, string windowsBuild, long diskFreeGb)
    {
        lock (gate)
        {
            ClientState? c = client;
            bool fresh = c is { Hello: not null, Killed: false, Status: not null, LastStatusAt: not null } &&
                now - c.LastStatusAt!.Value <= options.StatusTimeout;

            HeartbeatApp app;
            IReadOnlyList<HeartbeatDevice> devices = [];
            HeartbeatMedia media = new(0, false);
            HeartbeatQueues queues = new(0, 0, 0);
            string? inventoryHash = null;
            JsonElement? inventory = null;

            if (fresh)
            {
                StatusMessage status = c!.Status!;
                app = new HeartbeatApp(StateName(status.State), status.SessionId, status.LiveSince, c.LastStatusAt);
                devices = status.Devices
                    .Select(device => new HeartbeatDevice(device.Role, device.Driver, device.Model ?? "", device.Health,
                        device.Code, device.LocalOverride))
                    .ToList();
                media = new HeartbeatMedia(status.Media.SheetsRemaining, status.Media.Low);
                queues = new HeartbeatQueues(status.Outbox.Outbox, status.Outbox.Uploads, status.Outbox.Print);
                inventoryHash = status.InventoryHash;
                if (inventoryHash is not null && inventoryHash != lastSentInventoryHash && status.Inventory is { } value)
                    inventory = value.Clone();
            }
            else
            {
                app = new HeartbeatApp("down", null, null, lastStatusAt);
            }

            int applied = lastAppliedConfigVersion;
            int? pending = knownCloudConfigVersion is int known && known > applied ? known : null;
            var acks = pendingAcks.ToList();
            var payload = HeartbeatBuilder.Build(
                now,
                uptimeSeconds,
                new HeartbeatVersions(lastAppVersion, supervisorVersion, launcherVersion,
                    new Dictionary<string, string>(), windowsBuild),
                app,
                new HeartbeatUpdate(updaterState ?? "idle", updaterTarget, updaterError),
                applied,
                pending,
                devices,
                media,
                queues,
                diskFreeGb,
                inventoryHash,
                inventory,
                acks);
            return new HeartbeatSnapshot(payload, acks.Count, inventoryHash);
        }
    }

    public void MarkHeartbeatSuccess(int ackCount, string? inventoryHashSent)
    {
        lock (gate)
        {
            if (ackCount > 0)
            {
                int remove = Math.Min(ackCount, pendingAcks.Count);
                if (remove > 0) pendingAcks.RemoveRange(0, remove);
            }
            if (inventoryHashSent is not null) lastSentInventoryHash = inventoryHashSent;
        }
    }

    public IReadOnlyList<Outbound> ApplyHeartbeatResponse(HeartbeatResponse response, DateTimeOffset now)
    {
        lock (gate)
        {
            knownCloudConfigVersion = response.ConfigVersion;
            string? releaseVersion = response.Release?.Version;
            desiredReleaseVersion = string.IsNullOrWhiteSpace(releaseVersion) ? null : releaseVersion;
            desiredRelease = response.Release;
            lastMinimumVersion = response.MinVersion;
            upgradeRequired = false;

            foreach (BoothCommand command in response.Commands ?? [])
            {
                if (string.IsNullOrWhiteSpace(command.Id) || string.IsNullOrWhiteSpace(command.Kind)) continue;
                if (!seenCommandIds.Add(command.Id)) continue;
                if (command.ExpiresAt != default && command.ExpiresAt <= now)
                {
                    logger.LogInformation("Skipped expired command {CommandId} ({Kind})", command.Id, command.Kind);
                    continue;
                }
                pendingCommands.Add(new QueuedCommand(command));
            }

            return client is null ? [] : PlanReadyLocked(client);
        }
    }

    public void MarkUpgradeRequired()
    {
        lock (gate) upgradeRequired = true;
    }

    public WatchdogCandidate? WatchdogCandidate(DateTimeOffset now)
    {
        lock (gate)
        {
            if (client is not { Hello: not null, Killed: false } c) return null;
            DateTimeOffset baseline = c.LastStatusAt ?? c.HelloAt;
            if (now - baseline < options.StatusTimeout) return null;
            return new WatchdogCandidate(c.Connection, c.Hello.Pid, baseline);
        }
    }

    public void MarkWatchdogKilled(PipeConnection connection)
    {
        lock (gate)
        {
            if (client?.Connection != connection) return;
            client.Killed = true;
            client.Status = null;
            client.ReadySince = null;
            watchdogKillCount++;
        }
    }

    public Activity GetActivity(DateTimeOffset now)
    {
        lock (gate)
        {
            ClientState? c = client;
            bool fresh = c is { Hello: not null, Killed: false, Status: not null, LastStatusAt: not null } &&
                now - c.LastStatusAt!.Value <= options.StatusTimeout;
            if (!fresh) return new Activity(null, false, false, false, TimeSpan.Zero);
            StatusMessage status = c!.Status!;
            bool live = status.State == BoothState.Session || status.SessionId is not null;
            bool printing = status.State == BoothState.Printing || status.Outbox.Print > 0;
            bool capturing = status.State == BoothState.Session;
            if (live || printing)
            {
                c.ReadySince = null;
                return new Activity(live, true, printing, capturing, TimeSpan.Zero);
            }
            c.ReadySince ??= c.LastStatusAt ?? now;
            TimeSpan attract = now - c.ReadySince.Value;
            if (attract < TimeSpan.Zero) attract = TimeSpan.Zero;
            return new Activity(false, true, false, false, attract);
        }
    }

    public bool IsAppReadyForVersion(string version, DateTimeOffset now)
    {
        lock (gate)
        {
            if (client is not { Hello: not null, Status: not null, LastStatusAt: not null, Killed: false } c)
                return false;
            if (!string.Equals(c.Hello.Version, version, StringComparison.Ordinal)) return false;
            if (now - c.LastStatusAt!.Value > options.StatusTimeout) return false;
            return c.Status!.State == BoothState.Idle;
        }
    }

    private static bool IsReadyStatus(StatusMessage status) =>
        status.Outbox.Print == 0 &&
        status.State is BoothState.Idle or BoothState.Closed or BoothState.Maintenance;

    private IReadOnlyList<Outbound> PlanReadyLocked(ClientState c)
    {
        var messages = new List<Outbound>();
        if (c.Hello is null || c.Killed) return messages;

        string? target;
        string? state;
        if (updaterState is not null)
        {
            state = updaterState;
            target = updaterTarget;
        }
        else if (desiredReleaseVersion is not null)
        {
            state = "available";
            target = desiredReleaseVersion;
        }
        else
        {
            state = null;
            target = null;
        }
        if (state is not null)
        {
            if (c.LastUpdateState != state || c.LastUpdateTarget != target)
            {
                c.LastUpdateState = state;
                c.LastUpdateTarget = target;
                messages.Add(new Outbound(c.Connection,
                    new UpdateStatusMessage { State = state, Target = target },
                    ok => ResetUpdateStatus(c, state, target, ok)));
            }
        }
        else if (c.LastUpdateState is not null && c.LastUpdateState != "idle")
        {
            c.LastUpdateState = "idle";
            c.LastUpdateTarget = null;
            messages.Add(new Outbound(c.Connection,
                new UpdateStatusMessage { State = "idle", Target = null },
                ok => ResetUpdateStatus(c, "idle", null, ok)));
        }

        if (knownCloudConfigVersion is int known && known > lastAppliedConfigVersion &&
            c.LastSignalledConfigVersion != known)
        {
            c.LastSignalledConfigVersion = known;
            messages.Add(new Outbound(c.Connection,
                new ConfigAvailableMessage { Version = known },
                ok => ResetConfigSignal(c, known, ok)));
        }

        foreach (QueuedCommand queued in pendingCommands)
        {
            if (queued.InFlight) continue;
            queued.InFlight = true;
            messages.Add(new Outbound(c.Connection, ToCommandMessage(queued.Command),
                ok => CompleteCommandSend(queued, ok)));
        }
        return messages;
    }

    private void ResetUpdateStatus(ClientState c, string state, string? target, bool ok)
    {
        if (ok) return;
        lock (gate)
        {
            if (client == c && c.LastUpdateState == state && c.LastUpdateTarget == target)
            {
                c.LastUpdateState = null;
                c.LastUpdateTarget = null;
            }
        }
    }

    private void ResetConfigSignal(ClientState c, int version, bool ok)
    {
        if (ok) return;
        lock (gate)
        {
            if (client == c && c.LastSignalledConfigVersion == version) c.LastSignalledConfigVersion = null;
        }
    }

    private void CompleteCommandSend(QueuedCommand queued, bool ok)
    {
        lock (gate)
        {
            queued.InFlight = false;
            if (ok)
            {
                deliveredCommandIds.Add(queued.Command.Id);
                pendingCommands.Remove(queued);
            }
        }
    }

    private static CommandMessage ToCommandMessage(BoothCommand command) => new()
    {
        Id = command.Id,
        Kind = command.Kind,
        Args = command.Args.ValueKind == JsonValueKind.Object ? command.Args.Clone() : EmptyObject
    };

    internal static string StateName(BoothState state) => state switch
    {
        BoothState.Idle => "idle",
        BoothState.Session => "session",
        BoothState.Printing => "printing",
        BoothState.Maintenance => "maintenance",
        BoothState.Closed => "closed",
        _ => "down"
    };

    private sealed class ClientState(PipeConnection connection, DateTimeOffset helloAt)
    {
        public PipeConnection Connection { get; } = connection;
        public HelloMessage? Hello { get; set; }
        public DateTimeOffset HelloAt { get; set; } = helloAt;
        public StatusMessage? Status { get; set; }
        public DateTimeOffset? LastStatusAt { get; set; }
        public DateTimeOffset? ReadySince { get; set; }
        public bool Killed { get; set; }
        public int? LastSignalledConfigVersion { get; set; }
        public string? LastUpdateState { get; set; }
        public string? LastUpdateTarget { get; set; }
    }

    private sealed class QueuedCommand(BoothCommand command)
    {
        public BoothCommand Command { get; } = command;
        public bool InFlight { get; set; }
    }
}
