using System.Net;
using System.Text;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Protocol;
using Bykami.Booth.Supervisor;
using Microsoft.Extensions.Logging;
using Xunit;
using Activity = Bykami.Booth.Core.Activity;

namespace Bykami.Booth.Supervisor.Tests;

public sealed class UpdaterTests
{
    private static Activity Idle(TimeSpan? attract = null)
        => new(false, true, false, false, attract ?? TimeSpan.FromSeconds(30));

    private static void ServeZip(UpdateTestContext ctx, ReleaseFixture fixture)
        => ctx.DownloadHandler.Responder = request => ScriptedDownloadHandler.ServeRanges(fixture.ZipBytes, request);

    [Fact]
    public async Task EmptyReleaseKeyFailsClosedLogsOnceAndNeverInstalls()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.20", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture, keyPem: "");

        await updater.TickAsync(TestContext.Current.CancellationToken);
        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState state = ctx.ReadState();
        Assert.Equal("1.4.27", state.Current);
        Assert.Null(state.Pending);
        Assert.Equal(UpdateStages.Idle, state.Stage);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Empty(ctx.DownloadHandler.Requests);
        Assert.Empty(ctx.SelfTests);
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.Empty(ctx.Launches);
        Assert.Equal(1, ctx.Logger.Entries.Count(entry =>
            entry.Message.Contains("Release public key is not configured", StringComparison.Ordinal)));
        Assert.DoesNotContain(ctx.Pipe.Messages, message => message is ExitMessage);
    }

    [Fact]
    public async Task InvalidReleaseKeyPemAlsoFailsClosed()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.20", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture, keyPem: "not a pem key");

        await updater.TickAsync(TestContext.Current.CancellationToken);
        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Empty(ctx.DownloadHandler.Requests);
        Assert.Empty(ctx.SelfTests);
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.Equal(1, ctx.Logger.Entries.Count(entry =>
            entry.Message.Contains("Release public key is invalid", StringComparison.Ordinal)));
    }

    [Theory]
    [InlineData("signature")]
    [InlineData("product")]
    [InlineData("version")]
    public async Task BadSignatureWrongProductOrVersionMarksBadWithoutInstalling(string kind)
    {
        using var ctx = new UpdateTestContext();
        ReleaseFixture fixture;
        BoothRelease release;
        switch (kind)
        {
            case "signature":
                fixture = ReleaseFixture.Create();
                release = fixture.Release with { SignatureB64 = Convert.ToBase64String([1, 2, 3]) };
                break;
            case "product":
                fixture = ReleaseFixture.Create(product: "agent");
                release = fixture.Release;
                break;
            default:
                fixture = ReleaseFixture.Create(manifestVersion: "1.4.29");
                release = fixture.Release;
                break;
        }
        using (fixture)
        {
            ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
            ctx.Host.DesiredRelease = release;
            ctx.Host.Activity = Idle();
            ServeZip(ctx, fixture);
            Updater updater = ctx.CreateUpdater(fixture);

            await updater.TickAsync(TestContext.Current.CancellationToken);

            UpdateState state = ctx.ReadState();
            Assert.Equal("1.4.27", state.Current);
            Assert.Contains("1.4.28", state.Bad);
            Assert.Null(state.Pending);
            Assert.Equal(UpdateStages.Idle, state.Stage);
            Assert.Contains("verification", state.LastError, StringComparison.Ordinal);
            Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
            Assert.Empty(ctx.DownloadHandler.Requests);
            Assert.Empty(ctx.SelfTests);
            Assert.Empty(ctx.Service.ImagePaths);
            Assert.Empty(ctx.Launches);
            Assert.DoesNotContain(ctx.Pipe.Messages, message => message is ExitMessage);
            Assert.Equal(("idle", (string?)null), ctx.Host.LastStatus is var last ? (last.State, last.Target) : default);
        }
    }

    [Fact]
    public async Task SkipsReleasesBelowTheSecureFloor()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create(version: "1.9.0", minSecure: "1.9.0");
        ctx.SeedRoot("2.0.0", floor: "1.9.5", pointer: "2.0.0");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture, supervisorVersion: "2.0.0");

        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState state = ctx.ReadState();
        Assert.Equal("2.0.0", state.Current);
        Assert.Empty(state.Bad);
        Assert.Equal("1.9.5", state.Floor);
        Assert.Equal("2.0.0", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Empty(ctx.DownloadHandler.Requests);
        Assert.Empty(ctx.SelfTests);
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.Equal(("idle", (string?)null), ctx.Host.LastStatus is var last ? (last.State, last.Target) : default);
    }

    [Fact]
    public async Task ManifestMinSecureAboveReleaseVersionIsRejectedAndMarkedBad()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create(version: "1.4.28", minSecure: "1.4.29");
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState state = ctx.ReadState();
        Assert.Contains("1.4.28", state.Bad);
        Assert.Equal("1.4.27", state.Current);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Empty(ctx.DownloadHandler.Requests);
        Assert.Empty(ctx.SelfTests);
        Assert.Empty(ctx.Service.ImagePaths);
    }

    [Fact]
    public async Task BadListIsSkippedUnlessTheDesiredReleaseGenerationChanges()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        UpdateState seeded = new()
        {
            Current = "1.4.27",
            Previous = null,
            Pending = null,
            Attempts = 0,
            Bad = ["1.4.28"],
            Floor = "1.4.10",
            Stage = UpdateStages.Idle,
            Since = ctx.Timeline.Clock.GetUtcNow(),
            LastError = null
        };
        UpdateStateStore.Save(UpdateStateStore.UpdateStatePath(ctx.Root), seeded);
        UpdateStateStore.WriteCurrentVersion(ctx.Root, "1.4.27");
        Directory.CreateDirectory(Path.Combine(ctx.Root, "versions"));
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ServeZip(ctx, fixture);
        Updater fresh = ctx.CreateUpdater(fixture);

        await fresh.TickAsync(TestContext.Current.CancellationToken);

        Assert.Empty(ctx.DownloadHandler.Requests);
        Assert.Empty(ctx.SelfTests);
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.Contains("1.4.28", ctx.ReadState().Bad);

        using var second = new UpdateTestContext();
        using var valid = ReleaseFixture.Create();
        second.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        second.Host.DesiredRelease = valid.Release with { SignatureB64 = Convert.ToBase64String([1, 2, 3]) };
        second.Host.Activity = Idle();
        ServeZip(second, valid);
        Updater updater = second.CreateUpdater(valid);
        await updater.TickAsync(TestContext.Current.CancellationToken);
        Assert.Contains("1.4.28", second.ReadState().Bad);

        second.Host.DesiredRelease = valid.Release;
        await updater.TickAsync(TestContext.Current.CancellationToken);
        UpdateState state = second.ReadState();
        Assert.DoesNotContain("1.4.28", state.Bad);
        Assert.Equal("1.4.28", state.Pending);
        Assert.Equal(UpdateStages.Swapping, state.Stage);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(second.Root));
    }

    [Fact]
    public async Task LiveSessionDefersAndTheStagedArtifactIsReusedAfterIdle()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = new Activity(true, true, false, false, TimeSpan.Zero);
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState deferred = ctx.ReadState();
        Assert.Equal("1.4.27", deferred.Current);
        Assert.Null(deferred.Pending);
        Assert.Equal(UpdateStages.AwaitingIdle, deferred.Stage);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal(2, ctx.SelfTests.Count);
        Assert.Single(ctx.DownloadHandler.Requests);
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.Empty(ctx.Launches);
        Assert.DoesNotContain(ctx.Pipe.Messages, message => message is ExitMessage);
        Assert.Equal("awaiting_idle", ctx.Pipe.UpdateStatuses[^1].State);
        Assert.Equal("1.4.28", ctx.Pipe.UpdateStatuses[^1].Target);
        Assert.Contains(ctx.Logger.Entries, entry =>
            entry.Message.Contains("live session", StringComparison.Ordinal));

        ctx.Host.Activity = Idle();
        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState swapped = ctx.ReadState();
        Assert.Equal("1.4.28", swapped.Pending);
        Assert.Equal(UpdateStages.Swapping, swapped.Stage);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Single(ctx.DownloadHandler.Requests);
        Assert.Equal(2, ctx.SelfTests.Count);
        Assert.Single(ctx.Service.ImagePaths);
        Assert.Single(ctx.Launches);
        Assert.Contains(ctx.Pipe.Messages, message => message is ExitMessage);
    }

    [Fact]
    public async Task ShortAttractTimeDefersUntilThirtySeconds()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle(TimeSpan.FromSeconds(10));
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal("awaiting_idle", ctx.Host.LastStatus.State);
        Assert.Equal(UpdateStages.AwaitingIdle, ctx.ReadState().Stage);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Empty(ctx.Service.ImagePaths);

        ctx.Host.Activity = Idle(TimeSpan.FromSeconds(30));
        await updater.TickAsync(TestContext.Current.CancellationToken);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Single(ctx.Service.ImagePaths);
    }

    [Fact]
    public async Task OutsideTheUpdateWindowDefersNormalReleases()
    {
        using var ctx = new UpdateTestContext(new DateTimeOffset(2026, 12, 19, 5, 0, 0, TimeSpan.Zero));
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ctx.ConfigHandler.Responder = _ => UpdateTestHttp.ConfigJson(43, "Asia/Jakarta", "22:30", "09:30");
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal("awaiting_idle", ctx.Host.LastStatus.State);
        Assert.Equal("1.4.28", ctx.Host.LastStatus.Target);
        Assert.Equal(UpdateStages.AwaitingIdle, ctx.ReadState().Stage);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.Empty(ctx.Launches);
        Assert.DoesNotContain(ctx.Pipe.Messages, message => message is ExitMessage);
        CapturedRequest config = Assert.Single(ctx.ConfigHandler.Requests,
            request => request.PathAndQuery.StartsWith("/v1/booth/config", StringComparison.Ordinal));
        Assert.Equal("GET", config.Method);
        Assert.Equal("Bearer tok_test", config.Header("Authorization"));
        Assert.False(config.HasHeader("If-None-Match"));
    }

    [Theory]
    [InlineData(true, "1.3.0", false)]
    [InlineData(false, "1.4.28", false)]
    [InlineData(false, "1.3.0", true)]
    public async Task UrgentBelowMinimumOrManifestUrgentBypassesTheWindow(bool releaseUrgent, string minVersion,
        bool manifestUrgent)
    {
        using var ctx = new UpdateTestContext(new DateTimeOffset(2026, 12, 19, 5, 0, 0, TimeSpan.Zero));
        using var fixture = ReleaseFixture.Create(urgent: releaseUrgent, manifestUrgent: manifestUrgent);
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.LastMinimumVersion = minVersion;
        ctx.Host.Activity = Idle();
        ctx.ConfigHandler.Responder = _ => UpdateTestHttp.ConfigJson(43, "Asia/Jakarta", "22:30", "09:30");
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal("1.4.28", ctx.ReadState().Pending);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Single(ctx.Service.ImagePaths);
        Assert.Single(ctx.Launches);
    }

    [Fact]
    public async Task ConfiguredUpdateWindowFromCloudConfigIsHonored()
    {
        using var ctx = new UpdateTestContext(new DateTimeOffset(2026, 12, 19, 5, 30, 0, TimeSpan.Zero));
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ctx.ConfigHandler.Responder = _ => UpdateTestHttp.ConfigJson(46, "Asia/Jakarta", "11:30", "13:00");
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal("1.4.28", ctx.ReadState().Pending);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Single(ctx.Service.ImagePaths);
    }

    [Fact]
    public async Task UnresponsiveAppProceedsOnlyWhenNoLiveSessionExists()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = new Activity(null, false, false, false, TimeSpan.Zero);
        string? checkedPath = null;
        ctx.LiveSessionChecker = path =>
        {
            checkedPath = path;
            return LiveSessionProbeResult.None;
        };
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal(Path.Combine(ctx.Root, "booth.db"), checkedPath);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal("1.4.28", ctx.ReadState().Pending);
        Assert.Single(ctx.Service.ImagePaths);
    }

    [Theory]
    [InlineData(LiveSessionProbeResult.Live)]
    [InlineData(LiveSessionProbeResult.Unknown)]
    public async Task UnresponsiveAppDefersWhenLiveSessionExistsOrIsUnknown(LiveSessionProbeResult probe)
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = new Activity(null, false, false, false, TimeSpan.Zero);
        ctx.LiveSessionChecker = _ => probe;
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Null(ctx.ReadState().Pending);
        Assert.Equal(UpdateStages.AwaitingIdle, ctx.ReadState().Stage);
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.Empty(ctx.Launches);
        Assert.Equal("awaiting_idle", ctx.Host.LastStatus.State);
    }

    [Fact]
    public async Task DownloadResumesFromRangeAndRejectsHashOrSizeMismatch()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        string downloadDirectory = Path.Combine(ctx.Root, "versions", "1.4.28.download");
        Directory.CreateDirectory(downloadDirectory);
        string zipPath = Path.Combine(downloadDirectory, "bykami-booth-1.4.28-win-x64.zip");
        File.WriteAllBytes(zipPath, fixture.ZipBytes[..10]);
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ctx.DownloadHandler.Responder = request =>
        {
            Assert.Equal("bytes=10-", request.Range);
            return ScriptedDownloadHandler.ServeRanges(fixture.ZipBytes, request);
        };
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        DownloadRequest request = Assert.Single(ctx.DownloadHandler.Requests);
        Assert.Equal("bytes=10-", request.Range);
        Assert.Null(request.Authorization);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal("1.4.28", ctx.ReadState().Pending);
        Assert.False(Directory.Exists(downloadDirectory));

        using var second = new UpdateTestContext();
        using var secondFixture = ReleaseFixture.Create();
        second.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        string secondDir = Path.Combine(second.Root, "versions", "1.4.28.download");
        Directory.CreateDirectory(secondDir);
        File.WriteAllBytes(Path.Combine(secondDir, "bykami-booth-1.4.28-win-x64.zip"),
            secondFixture.ZipBytes[..20]);
        second.Host.DesiredRelease = secondFixture.Release;
        second.Host.Activity = Idle();
        second.DownloadHandler.Responder = _ => ScriptedDownloadHandler.Bytes(secondFixture.ZipBytes);
        Updater secondUpdater = second.CreateUpdater(secondFixture);

        await secondUpdater.TickAsync(TestContext.Current.CancellationToken);

        DownloadRequest restarted = Assert.Single(second.DownloadHandler.Requests);
        Assert.Equal("bytes=20-", restarted.Range);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(second.Root));
        Assert.Equal("1.4.28", second.ReadState().Pending);

        using var mismatch = new UpdateTestContext();
        using var mismatchFixture = ReleaseFixture.Create();
        mismatch.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        mismatch.Host.DesiredRelease = mismatchFixture.Release;
        mismatch.Host.Activity = Idle();
        byte[] wrong = new byte[mismatchFixture.ZipBytes.Length];
        Array.Fill(wrong, (byte)0x5A);
        mismatch.DownloadHandler.Responder = _ => ScriptedDownloadHandler.Bytes(wrong);
        Updater mismatchUpdater = mismatch.CreateUpdater(mismatchFixture);

        await mismatchUpdater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState badState = mismatch.ReadState();
        Assert.Contains("1.4.28", badState.Bad);
        Assert.Contains("integrity", badState.LastError, StringComparison.Ordinal);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(mismatch.Root));
        Assert.Empty(mismatch.SelfTests);
        Assert.Empty(mismatch.Service.ImagePaths);
        Assert.Single(mismatch.DownloadHandler.Requests);
    }

    [Fact]
    public async Task TransientDownloadFailureRetriesBoundedAndDoesNotMarkBad()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        int requestCount = 0;
        ctx.DownloadHandler.Responder = request =>
        {
            requestCount++;
            if (requestCount <= 2)
                return ApiFixtures.Json("""{"error":"unavailable"}""", HttpStatusCode.ServiceUnavailable);
            return ScriptedDownloadHandler.ServeRanges(fixture.ZipBytes, request);
        };
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState failed = ctx.ReadState();
        Assert.Empty(failed.Bad);
        Assert.Null(failed.Pending);
        Assert.Equal("download failed", failed.LastError);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal(2, ctx.DownloadHandler.Requests.Count);
        Assert.Empty(ctx.SelfTests);
        Assert.Equal("available", ctx.Host.LastStatus.State);
        Assert.Equal("1.4.28", ctx.Host.LastStatus.Target);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState swapped = ctx.ReadState();
        Assert.Equal("1.4.28", swapped.Pending);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal(3, ctx.DownloadHandler.Requests.Count);
        Assert.Equal(2, ctx.SelfTests.Count);
        Assert.Single(ctx.Service.ImagePaths);
    }

    [Theory]
    [InlineData("../escape.txt")]
    [InlineData("/escape.txt")]
    [InlineData("app/../../escape.txt")]
    [InlineData("C:/escape.txt")]
    public async Task ZipSlipEntriesAreRejectedAndMarkBad(string entryName)
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create(extraEntryName: entryName);
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState state = ctx.ReadState();
        Assert.Contains("1.4.28", state.Bad);
        Assert.Contains("unsafe archive entry", state.LastError, StringComparison.Ordinal);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Empty(ctx.SelfTests);
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.False(File.Exists(Path.Combine(ctx.Root, "escape.txt")));
        Assert.False(File.Exists(Path.Combine(ctx.Root, "versions", "escape.txt")));
        Assert.False(File.Exists(Path.Combine(Path.GetDirectoryName(ctx.Root)!, "escape.txt")));
        Assert.False(Directory.Exists(Path.Combine(ctx.Root, "versions", "1.4.28.staging")));
    }

    [Fact]
    public async Task MissingLayoutFilesMarkBad()
    {
        using var fixture = ReleaseFixture.Create();
        using var stream = new MemoryStream();
        using (var archive = new System.IO.Compression.ZipArchive(stream, System.IO.Compression.ZipArchiveMode.Create,
                   leaveOpen: true))
        {
            var entry = archive.CreateEntry("app/Bykami.Booth.App.exe");
            using Stream output = entry.Open();
            output.Write([1, 2, 3]);
        }
        byte[] zip = stream.ToArray();
        using var ctx = new UpdateTestContext();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        var release = BuildCustomRelease(fixture.Key, "1.4.28", zip, new string('a', 64));
        ctx.Host.DesiredRelease = release;
        ctx.Host.Activity = Idle();
        ctx.DownloadHandler.Responder = request => ScriptedDownloadHandler.ServeRanges(zip, request);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState state = ctx.ReadState();
        Assert.Contains("1.4.28", state.Bad);
        Assert.Contains("layout", state.LastError, StringComparison.Ordinal);
        Assert.Empty(ctx.SelfTests);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
    }

    private static BoothRelease BuildCustomRelease(System.Security.Cryptography.ECDsa key, string version, byte[] zip,
        string launcherHash)
    {
        string hash = Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(zip));
        var manifest = new Manifest("release", "bykami-booth", version, "abcdef",
            new DateTimeOffset(2026, 12, 19, 12, 0, 0, TimeSpan.Zero), "1.4.20", 1, new Requirements(22621),
            [new ReleaseFile($"bykami-booth-{version}-win-x64.zip", zip.Length, hash)], ["1001_spool_job.sql"],
            launcherHash);
        byte[] bytes = System.Text.Json.JsonSerializer.SerializeToUtf8Bytes(manifest,
            new System.Text.Json.JsonSerializerOptions { PropertyNamingPolicy = System.Text.Json.JsonNamingPolicy.SnakeCaseLower });
        byte[] signature = key.SignData((byte[])[.. "bykami-booth-manifest-v1\n"u8, .. bytes],
            System.Security.Cryptography.HashAlgorithmName.SHA256,
            System.Security.Cryptography.DSASignatureFormat.IeeeP1363FixedFieldConcatenation);
        return new BoothRelease(version, Convert.ToBase64String(bytes), Convert.ToBase64String(signature),
            [$"https://github.com/example/bykami/releases/download/booth-v{version}/bykami-booth-{version}-win-x64.zip"],
            false);
    }

    [Fact]
    public async Task SelfTestFailureMarksBadAndStopsBeforeSwap()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ctx.SelfTest = (exe, _, _) => Task.FromResult(new SelfTestResult(
            exe.EndsWith("Bykami.Booth.Supervisor.exe", StringComparison.Ordinal), 0));
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal(2, ctx.SelfTests.Count);
        Assert.EndsWith(Path.Combine("versions", "1.4.28", "supervisor", "Bykami.Booth.Supervisor.exe"),
            ctx.SelfTests[0].ExecutablePath, StringComparison.Ordinal);
        Assert.EndsWith(Path.Combine("versions", "1.4.28", "app", "Bykami.Booth.App.exe"),
            ctx.SelfTests[1].ExecutablePath, StringComparison.Ordinal);
        foreach (SelfTestCall call in ctx.SelfTests)
        {
            Assert.Contains("--self-test --root", call.Arguments, StringComparison.Ordinal);
            Assert.Contains(ctx.Root, call.Arguments, StringComparison.Ordinal);
            Assert.Equal(TimeSpan.FromSeconds(60), call.Timeout);
        }
        UpdateState state = ctx.ReadState();
        Assert.Contains("1.4.28", state.Bad);
        Assert.Equal("app self-test failed", state.LastError);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Empty(ctx.Service.ImagePaths);
        Assert.Empty(ctx.Launches);
        Assert.DoesNotContain(ctx.Pipe.Messages, message => message is ExitMessage);
    }

    [Fact]
    public async Task FullHappyPathSwapBootVerifyProbationAndCommitPrunesOldVersions()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", previous: "1.4.26", pointer: "1.4.27");
        ctx.WriteLauncher("launcher-old");
        ctx.WriteVersionDir("1.4.27");
        ctx.WriteVersionDir("1.4.20");
        Directory.CreateDirectory(Path.Combine(ctx.Root, "versions", "1.4.28.staging"));
        Directory.CreateDirectory(Path.Combine(ctx.Root, "versions", "1.4.28"));
        File.WriteAllText(Path.Combine(ctx.Root, "versions", "1.4.28", "incomplete.txt"), "leftover");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ctx.Host.AppPid = 4242;
        ctx.Alive[4242] = true;
        ctx.Pipe.OnSend = message =>
        {
            if (message is ExitMessage) ctx.Alive[4242] = false;
        };
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture, "1.4.27");

        await updater.TickAsync(TestContext.Current.CancellationToken);

        UpdateState swapped = ctx.ReadState();
        Assert.Equal("1.4.27", swapped.Current);
        Assert.Equal("1.4.27", swapped.Previous);
        Assert.Equal("1.4.28", swapped.Pending);
        Assert.Equal(0, swapped.Attempts);
        Assert.Empty(swapped.Bad);
        Assert.Equal("1.4.20", swapped.Floor);
        Assert.Equal(UpdateStages.Swapping, swapped.Stage);
        Assert.Null(swapped.LastError);
        Assert.NotNull(swapped.Since);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal(fixture.LauncherBytes, File.ReadAllBytes(Path.Combine(ctx.Root, "Bykami.Booth.Launcher.exe")));
        Assert.Equal("launcher-old", File.ReadAllText(Path.Combine(ctx.Root, "Bykami.Booth.Launcher.exe.old")));
        Assert.False(Directory.Exists(Path.Combine(ctx.Root, "versions", "1.4.28.download")));
        Assert.False(Directory.Exists(Path.Combine(ctx.Root, "versions", "1.4.28.staging")));
        Assert.True(File.Exists(Path.Combine(ctx.Root, "versions", "1.4.28", "app", "Bykami.Booth.App.exe")));
        Assert.False(File.Exists(Path.Combine(ctx.Root, "versions", "1.4.28", "incomplete.txt")));
        Assert.Equal(2, ctx.SelfTests.Count);
        DownloadRequest download = Assert.Single(ctx.DownloadHandler.Requests);
        Assert.Equal(HttpMethod.Get, download.Method);
        Assert.Null(download.Range);
        Assert.Null(download.Authorization);
        string newSupervisor = Path.Combine(ctx.Root, "versions", "1.4.28", "supervisor",
            "Bykami.Booth.Supervisor.exe");
        Assert.Equal(new[] { newSupervisor }, ctx.Service.ImagePaths);
        var launch = Assert.Single(ctx.Launches);
        Assert.Equal(newSupervisor, launch.Executable);
        Assert.Equal(new[] { "--restart-service" }, launch.Arguments);
        Assert.Empty(ctx.Kills);
        string[] states = ctx.Pipe.UpdateStatuses.Select(status => status.State).ToArray();
        Assert.Equal(new[] { "available", "verifying", "downloading", "verifying", "swapping" }, states);
        Assert.All(ctx.Pipe.UpdateStatuses, status => Assert.Equal("1.4.28", status.Target));
        ExitMessage exit = Assert.Single(ctx.Pipe.Messages.OfType<ExitMessage>());
        Assert.Equal(ExitReason.Update, exit.Reason);

        ctx.Host.DesiredRelease = null;
        ctx.Host.ClearStatuses();
        ctx.Host.AppReady = false;
        ctx.Host.ReadyVersion = null;
        ctx.Host.AppHelloCount = 5;
        ctx.Host.WatchdogKillCount = 2;
        ctx.Host.AppPid = null;
        ctx.WriteVersionDir("1.4.21");
        int attemptsSeenDuringWait = -1;
        ctx.Timeline.OnDelay = (_, count) =>
        {
            if (count == 1)
            {
                attemptsSeenDuringWait = ctx.ReadState().Attempts;
                ctx.Host.ReadyVersion = "1.4.28";
                ctx.Host.AppReady = true;
            }
        };
        int launchesBefore = ctx.Launches.Count;
        int imagesBefore = ctx.Service.ImagePaths.Count;
        int pipeBefore = ctx.Pipe.Messages.Count;
        Updater verifier = ctx.CreateUpdater(fixture, "1.4.28");

        await verifier.VerifyPendingAsync(TestContext.Current.CancellationToken);

        Assert.Equal(1, attemptsSeenDuringWait);
        UpdateState committed = ctx.ReadState();
        Assert.Equal("1.4.28", committed.Current);
        Assert.Equal("1.4.27", committed.Previous);
        Assert.Null(committed.Pending);
        Assert.Equal(0, committed.Attempts);
        Assert.Empty(committed.Bad);
        Assert.Equal("1.4.20", committed.Floor);
        Assert.Equal(UpdateStages.Idle, committed.Stage);
        Assert.Null(committed.LastError);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.True(Directory.Exists(Path.Combine(ctx.Root, "versions", "1.4.28")));
        Assert.True(Directory.Exists(Path.Combine(ctx.Root, "versions", "1.4.27")));
        Assert.False(Directory.Exists(Path.Combine(ctx.Root, "versions", "1.4.20")));
        Assert.False(Directory.Exists(Path.Combine(ctx.Root, "versions", "1.4.21")));
        Assert.Equal(launchesBefore, ctx.Launches.Count);
        Assert.Equal(imagesBefore, ctx.Service.ImagePaths.Count);
        var bootMessages = ctx.Pipe.Messages.Skip(pipeBefore).ToList();
        Assert.Equal(new[] { "verifying", "committed" },
            bootMessages.OfType<UpdateStatusMessage>().Select(status => status.State).ToArray());
        Assert.All(bootMessages.OfType<UpdateStatusMessage>(), status => Assert.Equal("1.4.28", status.Target));
        Assert.Equal(("committed", "1.4.28"), ctx.Host.LastStatus is var last ? (last.State, last.Target) : default);

        await verifier.VerifyPendingAsync(TestContext.Current.CancellationToken);
        Assert.Equal("1.4.28", ctx.ReadState().Current);
        Assert.Null(ctx.ReadState().Pending);
    }

    [Fact]
    public async Task LauncherIsNotTouchedWhenItsHashAlreadyMatches()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        File.WriteAllBytes(Path.Combine(ctx.Root, "Bykami.Booth.Launcher.exe"), fixture.LauncherBytes);
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal("1.4.28", ctx.ReadState().Pending);
        Assert.False(File.Exists(Path.Combine(ctx.Root, "Bykami.Booth.Launcher.exe.old")));
        Assert.Equal(fixture.LauncherBytes, File.ReadAllBytes(Path.Combine(ctx.Root, "Bykami.Booth.Launcher.exe")));
    }

    [Fact]
    public async Task HungAppIsKilledAfterTheExitTimeout()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        ctx.SeedRoot("1.4.27", floor: "1.4.10", pointer: "1.4.27");
        ctx.Host.DesiredRelease = fixture.Release;
        ctx.Host.Activity = Idle();
        ctx.Host.AppPid = 909;
        ctx.ProcessAliveOverride = _ => true;
        ServeZip(ctx, fixture);
        Updater updater = ctx.CreateUpdater(fixture);

        await updater.TickAsync(TestContext.Current.CancellationToken);

        Assert.Equal(new[] { 909 }, ctx.Kills);
        Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal("1.4.28", ctx.ReadState().Pending);
        Assert.Single(ctx.Service.ImagePaths);
        Assert.Single(ctx.Launches);
    }

    private static void SeedPendingBoot(UpdateTestContext ctx, string current = "1.4.27",
        string target = "1.4.28", int attempts = 0, string stage = UpdateStages.Swapping)
    {
        var state = new UpdateState
        {
            Current = current,
            Previous = current,
            Pending = target,
            Attempts = attempts,
            Bad = [],
            Floor = "1.4.20",
            Stage = stage,
            Since = ctx.Timeline.Clock.GetUtcNow(),
            LastError = null
        };
        UpdateStateStore.Save(UpdateStateStore.UpdateStatePath(ctx.Root), state);
        UpdateStateStore.WriteCurrentVersion(ctx.Root, target);
        ctx.WriteVersionDir(current);
        ctx.WriteVersionDir(target);
        ctx.Host.AppPid = 5150;
        ctx.Alive[5150] = true;
        ctx.Pipe.OnSend = message =>
        {
            if (message is ExitMessage) ctx.Alive[5150] = false;
        };
    }

    [Fact]
    public async Task ProbationAppRestartsRollBackAndRepeatedRollbackIsIdempotent()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        SeedPendingBoot(ctx);
        ctx.Host.ReadyVersion = "1.4.28";
        ctx.Host.AppReady = true;
        ctx.Host.AppHelloCount = 3;
        ctx.Host.WatchdogKillCount = 1;
        ctx.Timeline.OnDelay = (_, count) =>
        {
            if (count == 1) ctx.Host.AppHelloCount += 2;
        };
        Updater updater = ctx.CreateUpdater(fixture, "1.4.28");

        await updater.VerifyPendingAsync(TestContext.Current.CancellationToken);

        UpdateState rolledBack = ctx.ReadState();
        Assert.Equal("1.4.27", rolledBack.Current);
        Assert.Equal("1.4.27", rolledBack.Previous);
        Assert.Null(rolledBack.Pending);
        Assert.Contains("1.4.28", rolledBack.Bad);
        Assert.Single(rolledBack.Bad);
        Assert.Equal(UpdateStages.RolledBack, rolledBack.Stage);
        Assert.Equal(1, rolledBack.Attempts);
        Assert.Equal("app restarted", rolledBack.LastError);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        string previousSupervisor = Path.Combine(ctx.Root, "versions", "1.4.27", "supervisor",
            "Bykami.Booth.Supervisor.exe");
        Assert.Equal(new[] { previousSupervisor }, ctx.Service.ImagePaths);
        var launch = Assert.Single(ctx.Launches);
        Assert.Equal(previousSupervisor, launch.Executable);
        Assert.Equal(new[] { "--restart-service" }, launch.Arguments);
        Assert.Contains(ctx.Pipe.Messages, message => message is ExitMessage);
        UpdateStatusMessage lastPipe = ctx.Pipe.UpdateStatuses[^1];
        Assert.Equal("rolled_back", lastPipe.State);
        Assert.Equal("1.4.28", lastPipe.Target);
        Assert.Equal(("rolled_back", "1.4.28"), ctx.Host.LastStatus is var last ? (last.State, last.Target) : default);
        Assert.Equal(new[] { 5150 }, ctx.Alive.Where(pair => !pair.Value).Select(pair => pair.Key).ToArray());

        int launchesAfterRollback = ctx.Launches.Count;
        int exitsAfterRollback = ctx.Pipe.Messages.OfType<ExitMessage>().Count();
        UpdateState reloaded = ctx.ReadState();
        bool again = await updater.RollbackAsync(reloaded, "1.4.28", "repeat", TestContext.Current.CancellationToken);
        Assert.True(again);
        UpdateState repeated = ctx.ReadState();
        Assert.Single(repeated.Bad);
        Assert.Equal("1.4.27", repeated.Current);
        Assert.Null(repeated.Pending);
        Assert.Equal(UpdateStages.RolledBack, repeated.Stage);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal(launchesAfterRollback, ctx.Launches.Count);
        Assert.Equal(exitsAfterRollback, ctx.Pipe.Messages.OfType<ExitMessage>().Count());
    }

    [Fact]
    public async Task ProbationWatchdogKillRollsBack()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        SeedPendingBoot(ctx);
        ctx.Host.ReadyVersion = "1.4.28";
        ctx.Host.AppReady = true;
        ctx.Host.AppHelloCount = 1;
        ctx.Host.WatchdogKillCount = 4;
        ctx.Timeline.OnDelay = (_, count) =>
        {
            if (count == 1) ctx.Host.WatchdogKillCount++;
        };
        Updater updater = ctx.CreateUpdater(fixture, "1.4.28");

        await updater.VerifyPendingAsync(TestContext.Current.CancellationToken);

        UpdateState state = ctx.ReadState();
        Assert.Equal(UpdateStages.RolledBack, state.Stage);
        Assert.Equal("watchdog kill", state.LastError);
        Assert.Contains("1.4.28", state.Bad);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal("1.4.27", state.Current);
        Assert.Equal(new[] { Path.Combine(ctx.Root, "versions", "1.4.27", "supervisor", "Bykami.Booth.Supervisor.exe") },
            ctx.Service.ImagePaths);
        Assert.Single(ctx.Launches);
    }

    [Fact]
    public async Task AttemptsAboveThreeRollBackImmediatelyAfterPersistingTheIncrement()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        SeedPendingBoot(ctx, attempts: 3);
        ctx.Host.AppReady = false;
        int attemptsDuringRollback = -1;
        ctx.Service.OnChangeImagePath = _ => attemptsDuringRollback = ctx.ReadState().Attempts;
        Updater updater = ctx.CreateUpdater(fixture, "1.4.28");

        await updater.VerifyPendingAsync(TestContext.Current.CancellationToken);

        Assert.Equal(4, attemptsDuringRollback);
        UpdateState state = ctx.ReadState();
        Assert.Equal(4, state.Attempts);
        Assert.Equal(UpdateStages.RolledBack, state.Stage);
        Assert.Equal("too many boot attempts", state.LastError);
        Assert.Contains("1.4.28", state.Bad);
        Assert.Null(state.Pending);
        Assert.Equal("1.4.27", state.Current);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal("rolled_back", ctx.Pipe.UpdateStatuses[^1].State);
        Assert.Equal("1.4.28", ctx.Pipe.UpdateStatuses[^1].Target);
        Assert.Empty(ctx.SelfTests);
        Assert.Equal(0, ctx.Timeline.DelayCount);
        Assert.Single(ctx.Launches);
    }

    [Fact]
    public async Task BootHelloTimeoutRollsBack()
    {
        using var ctx = new UpdateTestContext();
        using var fixture = ReleaseFixture.Create();
        SeedPendingBoot(ctx);
        ctx.Host.AppReady = false;
        ctx.Host.ReadyVersion = null;
        Updater updater = ctx.CreateUpdater(fixture, "1.4.28");

        await updater.VerifyPendingAsync(TestContext.Current.CancellationToken);

        UpdateState state = ctx.ReadState();
        Assert.Equal(UpdateStages.RolledBack, state.Stage);
        Assert.Equal("app did not start", state.LastError);
        Assert.Contains("1.4.28", state.Bad);
        Assert.Equal("1.4.27", UpdateStateStore.ReadCurrentVersion(ctx.Root));
        Assert.Equal(1, state.Attempts);
        Assert.Single(ctx.Launches);
        Assert.True(ctx.Timeline.DelayCount > 0);
    }
}

public sealed class UpdateConfigFetcherTests
{
    [Fact]
    public async Task CachesEtagRefreshesOnIntervalAndOnConfigVersionChange()
    {
        var handler = new FakeApiHandler(_ => ApiFixtures.Json("""{"error":"nope"}""", HttpStatusCode.NotFound));
        var logger = new CapturingLogger();
        var api = new BoothApiClient(handler, new BoothApiOptions
        {
            BaseUrl = new Uri("https://api.test"),
            Version = "1.4.27",
            Component = BoothComponent.Supervisor,
            TokenProvider = () => "tok_test"
        });
        var fetcher = new UpdateConfigFetcher(api, logger);
        DateTimeOffset t0 = new(2026, 12, 19, 5, 0, 0, TimeSpan.Zero);
        TimeSpan interval = TimeSpan.FromMinutes(5);

        handler.Responder = _ => UpdateTestHttp.ConfigJson(43, "Asia/Jakarta", "22:30", "09:30");
        Assert.True(await fetcher.EnsureFreshAsync(43, t0, interval, TestContext.Current.CancellationToken));
        Assert.Equal(43, fetcher.Current!.Version);
        Assert.Equal("\"43\"", fetcher.ETag);
        Assert.Equal(new TimeOnly(22, 30), fetcher.Current.UpdateWindow!.Start);
        CapturedRequest first = Assert.Single(handler.Requests);
        Assert.Equal("GET", first.Method);
        Assert.Equal("/v1/booth/config", first.PathAndQuery);
        Assert.Equal("Bearer tok_test", first.Header("Authorization"));
        Assert.False(first.HasHeader("If-None-Match"));

        Assert.False(await fetcher.EnsureFreshAsync(43, t0.AddMinutes(1), interval, TestContext.Current.CancellationToken));
        Assert.Single(handler.Requests);

        handler.Responder = _ => UpdateTestHttp.NotModified("\"43\"");
        Assert.False(await fetcher.EnsureFreshAsync(43, t0.AddMinutes(5), interval, TestContext.Current.CancellationToken));
        Assert.Equal(2, handler.Requests.Count);
        Assert.Equal("\"43\"", handler.Requests[1].Header("If-None-Match"));
        Assert.Equal(43, fetcher.Current!.Version);

        handler.Responder = _ => UpdateTestHttp.ConfigJson(44, "Asia/Jakarta", "11:30", "13:00");
        Assert.True(await fetcher.EnsureFreshAsync(44, t0.AddMinutes(5).AddSeconds(1), interval, TestContext.Current.CancellationToken));
        Assert.Equal(3, handler.Requests.Count);
        Assert.Equal("\"43\"", handler.Requests[2].Header("If-None-Match"));
        Assert.Equal(44, fetcher.Current!.Version);
        Assert.Equal("\"44\"", fetcher.ETag);
        Assert.Equal(new TimeOnly(11, 30), fetcher.Current.UpdateWindow!.Start);

        handler.Responder = _ => ApiFixtures.Json("""{"error":"boom"}""", HttpStatusCode.InternalServerError);
        Assert.False(await fetcher.EnsureFreshAsync(45, t0.AddMinutes(6), interval, TestContext.Current.CancellationToken));
        Assert.Equal(4, handler.Requests.Count);
        Assert.Equal(44, fetcher.Current!.Version);
    }
}

public sealed class SqliteLiveSessionProbeTests
{
    [Fact]
    public void DetectsLiveSessionsReadOnlyAndFailsClosedOnCorruptDatabases()
    {
        using var temp = new TempRoot();
        string missing = Path.Combine(temp.Root, "missing.db");
        Assert.Equal(LiveSessionProbeResult.None, SqliteLiveSessionProbe.Check(missing));

        string database = Path.Combine(temp.Root, "booth.db");
        using (var connection = new Microsoft.Data.Sqlite.SqliteConnection("Data Source=" + database))
        {
            connection.Open();
            using var command = connection.CreateCommand();
            command.CommandText = """
                CREATE TABLE sessions (id TEXT PRIMARY KEY, state TEXT NOT NULL);
                INSERT INTO sessions(id, state) VALUES ('s1', 'closed');
                """;
            command.ExecuteNonQuery();
        }
        Assert.Equal(LiveSessionProbeResult.None, SqliteLiveSessionProbe.Check(database));
        using (var connection = new Microsoft.Data.Sqlite.SqliteConnection("Data Source=" + database))
        {
            connection.Open();
            using var command = connection.CreateCommand();
            command.CommandText = "INSERT INTO sessions(id, state) VALUES ('s2', 'awaiting_payment')";
            command.ExecuteNonQuery();
        }
        Assert.Equal(LiveSessionProbeResult.Live, SqliteLiveSessionProbe.Check(database));

        string corrupt = Path.Combine(temp.Root, "corrupt.db");
        File.WriteAllText(corrupt, "this is not a sqlite database");
        Assert.Equal(LiveSessionProbeResult.Unknown, SqliteLiveSessionProbe.Check(corrupt));
    }
}

public sealed class RestartServiceTests
{
    [Fact]
    public async Task StopsThenStartsAndWaitsForRunning()
    {
        var controller = new FakeServiceController { State = ServiceState.Running };
        var timeline = new FakeTimeline(DateTimeOffset.UnixEpoch);
        await RestartServiceRunner.RunAsync(controller, TimeSpan.FromSeconds(1), TimeSpan.FromSeconds(1),
            TimeSpan.FromMilliseconds(10), timeline.Clock, timeline.Delay, TestContext.Current.CancellationToken);
        Assert.Equal(["stop", "start"], controller.Calls);
    }

    [Fact]
    public async Task StartsAnAlreadyStoppedServiceWithoutStopping()
    {
        var controller = new FakeServiceController { State = ServiceState.Stopped };
        var timeline = new FakeTimeline(DateTimeOffset.UnixEpoch);
        await RestartServiceRunner.RunAsync(controller, TimeSpan.FromSeconds(1), TimeSpan.FromSeconds(1),
            TimeSpan.FromMilliseconds(10), timeline.Clock, timeline.Delay, TestContext.Current.CancellationToken);
        Assert.Equal(["start"], controller.Calls);
    }

    [Fact]
    public async Task StopAndStartTimeoutsFailAndModeReturnsExitCode()
    {
        var stopStuck = new FakeServiceController { State = ServiceState.Running, StopChangesState = false };
        var timeline = new FakeTimeline(DateTimeOffset.UnixEpoch);
        await Assert.ThrowsAsync<TimeoutException>(() => RestartServiceRunner.RunAsync(stopStuck,
            TimeSpan.FromMilliseconds(100), TimeSpan.FromMilliseconds(100), TimeSpan.FromMilliseconds(20),
            timeline.Clock, timeline.Delay, TestContext.Current.CancellationToken));
        int stopExit = await RestartServiceMode.RunAsync(["--restart-service"], stopStuck,
            new UpdaterOptions { ServiceStopTimeout = TimeSpan.FromMilliseconds(100), ServiceStartTimeout = TimeSpan.FromMilliseconds(100), ServicePollInterval = TimeSpan.FromMilliseconds(20) },
            timeline.Clock, timeline.Delay, TestContext.Current.CancellationToken);
        Assert.Equal(1, stopExit);

        var startStuck = new FakeServiceController { State = ServiceState.Stopped, StartChangesState = false };
        var startTimeline = new FakeTimeline(DateTimeOffset.UnixEpoch);
        await Assert.ThrowsAsync<TimeoutException>(() => RestartServiceRunner.RunAsync(startStuck,
            TimeSpan.FromMilliseconds(100), TimeSpan.FromMilliseconds(100), TimeSpan.FromMilliseconds(20),
            startTimeline.Clock, startTimeline.Delay, TestContext.Current.CancellationToken));
        int startExit = await RestartServiceMode.RunAsync(["--restart-service"], startStuck,
            new UpdaterOptions { ServiceStopTimeout = TimeSpan.FromMilliseconds(100), ServiceStartTimeout = TimeSpan.FromMilliseconds(100), ServicePollInterval = TimeSpan.FromMilliseconds(20) },
            startTimeline.Clock, startTimeline.Delay, TestContext.Current.CancellationToken);
        Assert.Equal(1, startExit);

        var ok = new FakeServiceController { State = ServiceState.Running };
        var okTimeline = new FakeTimeline(DateTimeOffset.UnixEpoch);
        int okExit = await RestartServiceMode.RunAsync(["--restart-service"], ok,
            new UpdaterOptions(), okTimeline.Clock, okTimeline.Delay, TestContext.Current.CancellationToken);
        Assert.Equal(0, okExit);
        Assert.Equal(["stop", "start"], ok.Calls);
    }
}
