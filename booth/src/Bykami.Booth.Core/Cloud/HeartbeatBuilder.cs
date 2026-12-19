using System.Text.Json;

namespace Bykami.Booth.Core.Cloud;

public static class HeartbeatBuilder
{
    public static HeartbeatRequest Build(
        DateTimeOffset boothTime,
        long uptimeS,
        HeartbeatVersions versions,
        HeartbeatApp app,
        HeartbeatUpdate update,
        int appliedConfigVersion,
        int? pendingConfigVersion,
        IReadOnlyList<HeartbeatDevice> devices,
        HeartbeatMedia media,
        HeartbeatQueues queues,
        long diskFreeGb,
        string? inventoryHash = null,
        JsonElement? inventory = null,
        IReadOnlyList<HeartbeatAck>? acks = null)
    {
        ArgumentNullException.ThrowIfNull(versions);
        ArgumentNullException.ThrowIfNull(app);
        ArgumentNullException.ThrowIfNull(update);
        ArgumentNullException.ThrowIfNull(devices);
        ArgumentNullException.ThrowIfNull(media);
        ArgumentNullException.ThrowIfNull(queues);
        return new HeartbeatRequest(
            boothTime,
            uptimeS,
            versions,
            app,
            update,
            new HeartbeatConfig(appliedConfigVersion, pendingConfigVersion),
            devices,
            media,
            queues,
            diskFreeGb,
            inventoryHash,
            inventory,
            acks ?? []);
    }
}
