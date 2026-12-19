using Bykami.Booth.Core.Protocol;

namespace Bykami.Booth.Core;

public enum CommandAction
{
    ReloadConfig,
    Doctor,
    CollectDiagnostics,
    ClearCache,
    RestartApp,
    ResyncFrames,
    Reboot,
    Unknown
}

public sealed record CommandDecision(CommandAction Action, AckStatus? ImmediateStatus = null, string? Detail = null);

/// <summary>
/// Command policy shared by the App command handler and tests. Commands that
/// have no implementation in this stage are acknowledged as rejected with an
/// explicit detail rather than silently dropped.
/// </summary>
public static class CommandPolicy
{
    public static CommandDecision Classify(string? kind) => kind switch
    {
        "reload_config" => new(CommandAction.ReloadConfig),
        "doctor" => new(CommandAction.Doctor),
        "collect_diagnostics" => new(CommandAction.CollectDiagnostics),
        "clear_cache" => new(CommandAction.ClearCache),
        "restart_app" => new(CommandAction.RestartApp),
        "resync_frames" => new(CommandAction.ResyncFrames, AckStatus.Rejected,
            "resync_frames belum tersedia: sinkronisasi frame HTTP di Stage 6b."),
        "reboot" => new(CommandAction.Reboot, AckStatus.Rejected,
            "reboot belum tersedia: jalur reboot Supervisor di Stage 6c."),
        _ => new(CommandAction.Unknown, AckStatus.Rejected, UnknownDetail(kind))
    };

    public static AckMessage Ack(string id, AckStatus status, string detail)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(id);
        return new AckMessage
        {
            Id = id,
            Status = status,
            Detail = detail ?? ""
        };
    }

    public static string StatusText(AckStatus status) => status switch
    {
        AckStatus.Done => "done",
        AckStatus.Failed => "failed",
        AckStatus.Rejected => "rejected",
        _ => "failed"
    };

    private static string UnknownDetail(string? kind)
    {
        if (string.IsNullOrWhiteSpace(kind)) return "perintah tidak dikenal.";
        string shown = kind.Trim();
        if (shown.Length > 60) shown = shown[..60];
        return $"perintah tidak dikenal: {shown}";
    }
}

public sealed partial class Store
{
    /// <summary>Records a command id once; false means it was already executed/seen.</summary>
    public bool TryBeginCommand(string id, DateTimeOffset at)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(id);
        return Execute("""
            INSERT INTO commands_seen(id,received_at) VALUES($0,$1)
            ON CONFLICT(id) DO NOTHING
            """, id, at.ToUnixTimeSeconds()) == 1;
    }

    public void FinishCommand(string id, string status, DateTimeOffset at)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(id);
        ArgumentException.ThrowIfNullOrWhiteSpace(status);
        if (Execute("UPDATE commands_seen SET finished_at=$1,status=$2 WHERE id=$0",
                id, at.ToUnixTimeSeconds(), status) != 1)
            throw new KeyNotFoundException($"Command {id} was not recorded.");
    }

    public bool CommandSeen(string id) => Number("SELECT count(*) FROM commands_seen WHERE id=$0", id) > 0;
}
