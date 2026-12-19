using System.Globalization;

namespace Bykami.Booth.Core.Cloud;

public enum ConfigRefreshStatus { NotModified, Pending, Ignored }

public sealed record ConfigRefreshResult(ConfigRefreshStatus Status, int? Version, BoothConfig? Config)
{
    public bool IsNotModified => Status == ConfigRefreshStatus.NotModified;
    public bool IsPending => Status == ConfigRefreshStatus.Pending;
    public bool IsIgnored => Status == ConfigRefreshStatus.Ignored;
}

/// <summary>
/// Fetches the resolved cloud config with the applied version's quoted ETag,
/// stores new snapshots and applies them only when the caller explicitly asks.
/// </summary>
public sealed class BoothConfigService
{
    private readonly BoothApiClient api;
    private readonly Store store;
    private readonly TimeProvider clock;
    private readonly SemaphoreSlim gate = new(1, 1);
    private BoothConfig? appliedConfig;
    private BoothConfig? pendingConfig;

    public BoothConfigService(BoothApiClient api, Store store, TimeProvider? clock = null)
    {
        this.api = api ?? throw new ArgumentNullException(nameof(api));
        this.store = store ?? throw new ArgumentNullException(nameof(store));
        this.clock = clock ?? TimeProvider.System;
        Restore();
    }

    public int? AppliedVersion => store.AppliedVersion;

    public int? PendingVersion
    {
        get
        {
            if (store.LatestSnapshot is not { } latest) return null;
            int? applied = store.AppliedVersion;
            return applied is null || latest.Version > applied ? latest.Version : null;
        }
    }

    public BoothConfig? AppliedConfig => appliedConfig;

    public BoothConfig? PendingConfig => pendingConfig;

    public async Task<ConfigRefreshResult> RefreshAsync(CancellationToken ct = default)
    {
        await gate.WaitAsync(ct);
        try
        {
            int? applied = store.AppliedVersion;
            string? etag = applied is null
                ? null
                : "\"" + applied.Value.ToString(CultureInfo.InvariantCulture) + "\"";
            var response = await api.GetConfigAsync(etag, ct);
            if (response.NotModified)
                return new ConfigRefreshResult(ConfigRefreshStatus.NotModified, applied, null);
            if (response.RawJson is null || response.Version is not int version)
                throw new BoothApiProtocolException("Config response is missing a document or version.");
            var document = BoothConfig.Parse(response.RawJson);
            if (document.Version != version)
                throw new BoothApiProtocolException(
                    $"Config document version {document.Version} does not match ETag version {version}.");

            int known = applied ?? -1;
            if (store.LatestSnapshot is { } latest && latest.Version > known) known = latest.Version;
            if (version <= known)
                return new ConfigRefreshResult(ConfigRefreshStatus.Ignored, version, null);

            store.SaveSnapshot(version, response.RawJson, clock.GetUtcNow());
            pendingConfig = document;
            return new ConfigRefreshResult(ConfigRefreshStatus.Pending, version, document);
        }
        finally
        {
            gate.Release();
        }
    }

    public BoothConfig ApplyPending(int version)
    {
        gate.Wait();
        try
        {
            if (store.AppliedVersion == version && appliedConfig is not null)
                return appliedConfig;
            if (PendingVersion != version || pendingConfig is null)
                throw new InvalidOperationException($"Config version {version} is not pending.");
            store.MarkApplied(version, clock.GetUtcNow());
            appliedConfig = pendingConfig;
            pendingConfig = null;
            return appliedConfig;
        }
        finally
        {
            gate.Release();
        }
    }

    private void Restore()
    {
        int? appliedVersion = store.AppliedVersion;
        var applied = store.AppliedSnapshot;
        appliedConfig = applied is null ? null : BoothConfig.Parse(applied.Body);
        var latest = store.LatestSnapshot;
        pendingConfig = latest is not null && (appliedVersion is null || latest.Version > appliedVersion)
            ? BoothConfig.Parse(latest.Body)
            : null;
    }
}
