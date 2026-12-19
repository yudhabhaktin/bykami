using System.Net;
using System.Text;
using Bykami.Booth.Core.Cloud;

public class BoothConfigServiceTests : Fixture
{
    private sealed record CapturedRequest(string? IfNoneMatch, HttpMethod Method, Uri Uri);

    private sealed class ConfigHandler : HttpMessageHandler
    {
        private readonly Queue<Func<HttpRequestMessage, HttpResponseMessage>> responses;

        public ConfigHandler(params Func<HttpRequestMessage, HttpResponseMessage>[] responses) =>
            this.responses = new Queue<Func<HttpRequestMessage, HttpResponseMessage>>(responses);

        public List<CapturedRequest> Requests { get; } = [];

        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,
            CancellationToken cancellationToken)
        {
            string? tag = request.Headers.TryGetValues("If-None-Match", out var values)
                ? string.Join(",", values)
                : null;
            Requests.Add(new CapturedRequest(tag, request.Method, request.RequestUri!));
            if (responses.Count == 0) throw new InvalidOperationException("No queued response.");
            return Task.FromResult(responses.Dequeue()(request));
        }
    }

    private static string ConfigJson(int version, string welcome = "Halo") => $$"""
        {"version":{{version}},"texts":{"welcome":"{{welcome}}"},"open_override":"auto"}
        """;

    private static HttpResponseMessage Json(string json, HttpStatusCode status = HttpStatusCode.OK,
        params (string Name, string Value)[] headers)
    {
        var response = new HttpResponseMessage(status)
        {
            Content = new StringContent(json, Encoding.UTF8, "application/json")
        };
        foreach (var (name, value) in headers) response.Headers.TryAddWithoutValidation(name, value);
        return response;
    }

    private static Func<HttpRequestMessage, HttpResponseMessage> Ok(int version, string welcome = "Halo") =>
        _ => Json(ConfigJson(version, welcome), headers: [("ETag", $"\"{version}\"")]);

    private static Func<HttpRequestMessage, HttpResponseMessage> NotModified(int version) =>
        _ =>
        {
            var response = new HttpResponseMessage(HttpStatusCode.NotModified);
            response.Headers.TryAddWithoutValidation("ETag", $"\"{version}\"");
            return response;
        };

    private BoothConfigService Service(ConfigHandler handler)
    {
        var client = new BoothApiClient(new HttpClient(handler), new BoothApiOptions
        {
            Version = "1.4.27",
            Component = BoothComponent.App,
            TokenProvider = () => "tok_test"
        });
        return new BoothConfigService(client, Db, Time);
    }

    [Fact]
    public void SnapshotStoreKeepsHistoryAndAppliedState()
    {
        var t1 = new DateTimeOffset(2027, 1, 10, 0, 0, 1, TimeSpan.Zero);
        var t2 = new DateTimeOffset(2027, 1, 10, 0, 0, 2, TimeSpan.Zero);
        var t3 = new DateTimeOffset(2027, 1, 10, 0, 0, 3, TimeSpan.Zero);
        var t4 = new DateTimeOffset(2027, 1, 10, 0, 0, 4, TimeSpan.Zero);
        Db.SaveSnapshot(1, "one", t1);
        Db.SaveSnapshot(3, "three", t3);
        Db.SaveSnapshot(2, "two", t2);
        Assert.Null(Db.AppliedVersion);
        Assert.Null(Db.AppliedSnapshot);
        Assert.Equal(3, Db.LatestSnapshot!.Version);
        Assert.Equal("three", Db.LatestSnapshot.Body);
        Assert.Equal(t3, Db.LatestSnapshot.FetchedAt);
        Assert.Equal(3, Db.Number("SELECT count(*) FROM config_snapshots"));
        Assert.Equal("one", Db.Snapshot(1)!.Body);

        Db.MarkApplied(1, t1);
        Assert.Equal(1, Db.AppliedVersion);
        Assert.Equal(t1, Db.AppliedSnapshot!.AppliedAt);
        Db.MarkApplied(3, t3);
        Assert.Equal(3, Db.AppliedVersion);
        Assert.Equal("one", Db.Snapshot(1)!.Body);
        Assert.Equal(t1, Db.Snapshot(1)!.AppliedAt);
        Assert.Equal(t1, Db.Snapshot(1)!.FetchedAt);
        Assert.Equal(t3, Db.Snapshot(3)!.AppliedAt);

        Db.SaveSnapshot(3, "three-updated", t4);
        Assert.Equal("three-updated", Db.Snapshot(3)!.Body);
        Assert.Equal(t4, Db.Snapshot(3)!.FetchedAt);
        Assert.Equal(t3, Db.Snapshot(3)!.AppliedAt);
        Assert.Equal(3, Db.Number("SELECT count(*) FROM config_snapshots"));

        Assert.Throws<KeyNotFoundException>(() => Db.MarkApplied(99, t1));
        Assert.Throws<ArgumentOutOfRangeException>(() => Db.SaveSnapshot(-1, "{}", t1));
        Assert.Throws<ArgumentException>(() => Db.SaveSnapshot(1, " ", t1));
    }

    [Fact]
    public async Task RefreshStoresPendingAndApplyMarksApplied()
    {
        var ct = TestContext.Current.CancellationToken;
        var handler = new ConfigHandler(Ok(1));
        var service = Service(handler);
        Assert.Null(service.AppliedVersion);
        Assert.Null(service.PendingVersion);
        Assert.Null(service.AppliedConfig);
        Assert.Null(service.PendingConfig);

        Time.Seconds = 1700000100;
        var fetchedAt = Time.GetUtcNow();
        var result = await service.RefreshAsync(ct);
        var request = Assert.Single(handler.Requests);
        Assert.Equal(HttpMethod.Get, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/config", request.Uri.AbsoluteUri);
        Assert.Null(request.IfNoneMatch);
        Assert.Equal(ConfigRefreshStatus.Pending, result.Status);
        Assert.True(result.IsPending);
        Assert.Equal(1, result.Version);
        Assert.Equal(1, result.Config!.Version);
        Assert.Equal("Halo", result.Config.Texts["welcome"]);

        Assert.Null(service.AppliedVersion);
        Assert.Equal(1, service.PendingVersion);
        Assert.Null(service.AppliedConfig);
        Assert.Equal(1, service.PendingConfig!.Version);
        var snapshot = Db.LatestSnapshot!;
        Assert.Equal(1, snapshot.Version);
        Assert.Equal(ConfigJson(1), snapshot.Body);
        Assert.Equal(fetchedAt, snapshot.FetchedAt);
        Assert.Null(snapshot.AppliedAt);
        Assert.Null(Db.AppliedVersion);

        Time.Seconds += 100;
        var appliedAt = Time.GetUtcNow();
        var applied = service.ApplyPending(1);
        Assert.Equal(1, applied.Version);
        Assert.Equal(applied, service.AppliedConfig);
        Assert.Equal(1, service.AppliedVersion);
        Assert.Null(service.PendingVersion);
        Assert.Null(service.PendingConfig);
        Assert.Equal(appliedAt, Db.AppliedSnapshot!.AppliedAt);
        Assert.Equal(1, Db.Number("SELECT count(*) FROM config_snapshots"));

        Time.Seconds += 10;
        Assert.Equal(applied, service.ApplyPending(1));
        Assert.Equal(appliedAt, Db.AppliedSnapshot!.AppliedAt);
    }

    [Fact]
    public async Task NotModifiedSendsQuotedAppliedEtagAndKeepsApplied()
    {
        var ct = TestContext.Current.CancellationToken;
        var handler = new ConfigHandler(Ok(42), NotModified(42));
        var service = Service(handler);
        Assert.Equal(ConfigRefreshStatus.Pending, (await service.RefreshAsync(ct)).Status);
        service.ApplyPending(42);
        var appliedAt = Db.AppliedSnapshot!.AppliedAt;
        Time.Seconds += 30;

        var result = await service.RefreshAsync(ct);
        Assert.Equal(2, handler.Requests.Count);
        Assert.Null(handler.Requests[0].IfNoneMatch);
        Assert.Equal("\"42\"", handler.Requests[1].IfNoneMatch);
        Assert.Equal(ConfigRefreshStatus.NotModified, result.Status);
        Assert.True(result.IsNotModified);
        Assert.Equal(42, result.Version);
        Assert.Null(result.Config);
        Assert.Equal(42, service.AppliedVersion);
        Assert.Equal(42, service.AppliedConfig!.Version);
        Assert.Null(service.PendingVersion);
        Assert.Null(service.PendingConfig);
        Assert.Equal(appliedAt, Db.AppliedSnapshot!.AppliedAt);
        Assert.Equal(1, Db.Number("SELECT count(*) FROM config_snapshots"));
    }

    [Fact]
    public async Task NewVersionIsPendingUntilAppliedAndRestoresAfterRestart()
    {
        var ct = TestContext.Current.CancellationToken;
        var first = new ConfigHandler(Ok(1));
        var initial = Service(first);
        await initial.RefreshAsync(ct);
        initial.ApplyPending(1);
        var appliedAt = Db.AppliedSnapshot!.AppliedAt;
        Time.Seconds += 10;

        var handler = new ConfigHandler(Ok(2));
        var service = Service(handler);
        Assert.Equal(1, service.AppliedVersion);
        Assert.Equal(1, service.AppliedConfig!.Version);
        Assert.Null(service.PendingVersion);
        Assert.Null(service.PendingConfig);
        var result = await service.RefreshAsync(ct);
        Assert.Equal("\"1\"", handler.Requests[0].IfNoneMatch);
        Assert.Equal(ConfigRefreshStatus.Pending, result.Status);
        Assert.Equal(2, result.Version);
        Assert.Equal(2, result.Config!.Version);
        Assert.Equal(1, service.AppliedVersion);
        Assert.Equal(2, service.PendingVersion);
        Assert.Equal(1, service.AppliedConfig!.Version);
        Assert.Equal(2, service.PendingConfig!.Version);
        Assert.Equal(2, Db.Number("SELECT count(*) FROM config_snapshots"));
        Assert.Equal(appliedAt, Db.Snapshot(1)!.AppliedAt);
        Assert.Null(Db.Snapshot(2)!.AppliedAt);
        Assert.Equal(0, Db.Number("SELECT coalesce(applied_at,0) FROM config_snapshots WHERE version=2"));

        var restarted = Service(new ConfigHandler());
        Assert.Equal(1, restarted.AppliedVersion);
        Assert.Equal(2, restarted.PendingVersion);
        Assert.Equal(1, restarted.AppliedConfig!.Version);
        Assert.Equal(2, restarted.PendingConfig!.Version);

        Time.Seconds += 5;
        var applied = restarted.ApplyPending(2);
        Assert.Equal(2, applied.Version);
        Assert.Equal(2, restarted.AppliedVersion);
        Assert.Null(restarted.PendingVersion);
        Assert.Null(restarted.PendingConfig);
        Assert.Equal(Time.GetUtcNow(), Db.Snapshot(2)!.AppliedAt);
        Assert.Equal(2, Db.Number("SELECT count(*) FROM config_snapshots"));
        Assert.Equal(appliedAt, Db.Snapshot(1)!.AppliedAt);
    }

    [Fact]
    public async Task OlderOrEqualVersionIsIgnoredAndNeverDowngrades()
    {
        var ct = TestContext.Current.CancellationToken;
        var handler = new ConfigHandler(Ok(5), Ok(4), Ok(5));
        var service = Service(handler);
        await service.RefreshAsync(ct);
        service.ApplyPending(5);
        var appliedAt = Db.AppliedSnapshot!.AppliedAt;
        var fetchedAt = Db.LatestSnapshot!.FetchedAt;
        Time.Seconds += 60;

        var older = await service.RefreshAsync(ct);
        Assert.Equal("\"5\"", handler.Requests[1].IfNoneMatch);
        Assert.Equal(ConfigRefreshStatus.Ignored, older.Status);
        Assert.True(older.IsIgnored);
        Assert.Equal(4, older.Version);
        Assert.Null(older.Config);
        Assert.Equal(5, service.AppliedVersion);
        Assert.Null(service.PendingVersion);
        Assert.Equal(5, Db.LatestSnapshot!.Version);
        Assert.Equal(fetchedAt, Db.LatestSnapshot.FetchedAt);
        Assert.Equal(appliedAt, Db.AppliedSnapshot!.AppliedAt);
        Assert.Equal(1, Db.Number("SELECT count(*) FROM config_snapshots"));
        Assert.Null(Db.Snapshot(4));

        var equal = await service.RefreshAsync(ct);
        Assert.Equal(ConfigRefreshStatus.Ignored, equal.Status);
        Assert.Equal(5, equal.Version);
        Assert.Null(equal.Config);
        Assert.Equal(1, Db.Number("SELECT count(*) FROM config_snapshots"));
        Assert.Equal(appliedAt, Db.AppliedSnapshot!.AppliedAt);
    }

    [Fact]
    public async Task OlderResponseDoesNotDowngradePendingSnapshot()
    {
        var ct = TestContext.Current.CancellationToken;
        var handler = new ConfigHandler(Ok(1), Ok(5), Ok(4));
        var service = Service(handler);
        await service.RefreshAsync(ct);
        service.ApplyPending(1);
        Time.Seconds += 5;
        await service.RefreshAsync(ct);
        var pendingFetchedAt = Db.Snapshot(5)!.FetchedAt;
        Assert.Equal(5, service.PendingVersion);
        Time.Seconds += 5;

        var result = await service.RefreshAsync(ct);
        Assert.Equal("\"1\"", handler.Requests[2].IfNoneMatch);
        Assert.Equal(ConfigRefreshStatus.Ignored, result.Status);
        Assert.Equal(5, service.PendingVersion);
        Assert.Equal(5, service.PendingConfig!.Version);
        Assert.Equal(1, service.AppliedVersion);
        Assert.Null(Db.Snapshot(4));
        Assert.Equal(pendingFetchedAt, Db.Snapshot(5)!.FetchedAt);
        Assert.Null(Db.Snapshot(5)!.AppliedAt);
        Assert.Equal(2, Db.Number("SELECT count(*) FROM config_snapshots"));
    }

    [Fact]
    public async Task RefreshFailuresPropagateTypedAndLeaveAppliedIntact()
    {
        var ct = TestContext.Current.CancellationToken;
        var handler = new ConfigHandler(
            Ok(3),
            _ => throw new HttpRequestException("offline"),
            _ => Json("not json"),
            _ => Json("""{"version":4,"opening_hours":{"open":"bad","close":"22:00"}}""",
                headers: [("ETag", "\"4\"")]),
            _ => Json("""{"error":"boom","code":"server"}""", HttpStatusCode.InternalServerError),
            _ => Json("""{"version":5}""", headers: [("ETag", "\"6\"")]));
        var service = Service(handler);
        await service.RefreshAsync(ct);
        service.ApplyPending(3);
        var appliedAt = Db.AppliedSnapshot!.AppliedAt;
        var body = Db.Snapshot(3)!.Body;

        var transport = await Assert.ThrowsAsync<BoothApiTransportException>(() => service.RefreshAsync(ct));
        Assert.False(transport.TimedOut);
        await Assert.ThrowsAsync<BoothApiProtocolException>(() => service.RefreshAsync(ct));
        await Assert.ThrowsAsync<BoothConfigException>(() => service.RefreshAsync(ct));
        var http = await Assert.ThrowsAsync<BoothApiException>(() => service.RefreshAsync(ct));
        Assert.Equal(HttpStatusCode.InternalServerError, http.StatusCode);
        Assert.Equal("boom", http.Error);
        Assert.Equal("server", http.Code);
        await Assert.ThrowsAsync<BoothApiProtocolException>(() => service.RefreshAsync(ct));

        Assert.Equal(3, service.AppliedVersion);
        Assert.Equal(3, service.AppliedConfig!.Version);
        Assert.Null(service.PendingVersion);
        Assert.Null(service.PendingConfig);
        Assert.Equal(1, Db.Number("SELECT count(*) FROM config_snapshots"));
        Assert.Equal(body, Db.Snapshot(3)!.Body);
        Assert.Equal(appliedAt, Db.Snapshot(3)!.AppliedAt);
    }

    [Fact]
    public async Task ApplyPendingRejectsUnknownAndNonPendingVersions()
    {
        var ct = TestContext.Current.CancellationToken;
        var service = Service(new ConfigHandler(Ok(2)));
        Assert.Throws<InvalidOperationException>(() => service.ApplyPending(1));
        Assert.Equal(0, Db.Number("SELECT count(*) FROM config_snapshots"));

        await service.RefreshAsync(ct);
        Assert.Throws<InvalidOperationException>(() => service.ApplyPending(0));
        Assert.Throws<InvalidOperationException>(() => service.ApplyPending(1));
        Assert.Throws<InvalidOperationException>(() => service.ApplyPending(3));
        Assert.Null(service.AppliedVersion);
        Assert.Equal(2, service.PendingVersion);

        var applied = service.ApplyPending(2);
        Assert.Equal(2, applied.Version);
        Assert.Throws<InvalidOperationException>(() => service.ApplyPending(0));
        Assert.Throws<InvalidOperationException>(() => service.ApplyPending(3));
    }

    [Fact]
    public async Task ConfigDocumentVersionMustMatchEtagVersion()
    {
        var ct = TestContext.Current.CancellationToken;
        var handler = new ConfigHandler(
            _ => Json("""{"version":5}""", headers: [("ETag", "\"6\"")]));
        var service = Service(handler);
        await Assert.ThrowsAsync<BoothApiProtocolException>(() => service.RefreshAsync(ct));
        Assert.Null(service.AppliedVersion);
        Assert.Null(service.PendingVersion);
        Assert.Equal(0, Db.Number("SELECT count(*) FROM config_snapshots"));
    }
}
