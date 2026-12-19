using System.Net;
using System.Text;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Cloud;

public class BoothApiClientTests
{
    private static readonly MachineInfo Machine = new("booth-pc-1", "26100", "machine-fingerprint");
    private static readonly DateTimeOffset Stamp = new(2027, 1, 10, 8, 0, 0, TimeSpan.Zero);

    private sealed record Captured(HttpMethod Method, Uri Uri, IReadOnlyDictionary<string, string> Headers, byte[] Body)
    {
        public string Text => Encoding.UTF8.GetString(Body);
        public string Header(string name) => Headers.TryGetValue(name, out var value) ? value : throw new InvalidOperationException("Missing header " + name);
        public bool HasHeader(string name) => Headers.ContainsKey(name);
    }

    private sealed class Handler : HttpMessageHandler
    {
        private readonly Func<Captured, CancellationToken, Task<HttpResponseMessage>> respond;

        public Handler(Func<Captured, HttpResponseMessage> respond)
            : this((request, _) => Task.FromResult(respond(request)))
        {
        }

        public Handler(Func<Captured, CancellationToken, Task<HttpResponseMessage>> respond) => this.respond = respond;

        public List<Captured> Requests { get; } = [];

        protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancellationToken)
        {
            var headers = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase);
            foreach (var header in request.Headers) headers[header.Key] = string.Join(",", header.Value);
            byte[] body = [];
            if (request.Content is not null)
            {
                foreach (var header in request.Content.Headers) headers[header.Key] = string.Join(",", header.Value);
                body = await request.Content.ReadAsByteArrayAsync(cancellationToken);
            }
            var captured = new Captured(request.Method, request.RequestUri!, headers, body);
            Requests.Add(captured);
            return await respond(captured, cancellationToken);
        }
    }

    private static BoothApiClient Client(Handler handler, string? token = "tok_test",
        BoothComponent component = BoothComponent.Supervisor, string version = "1.4.27")
        => new(new HttpClient(handler), new BoothApiOptions
        {
            Version = version,
            Component = component,
            TokenProvider = token is null ? null : () => token
        });

    private static HttpResponseMessage JsonResponse(string json, HttpStatusCode status = HttpStatusCode.OK,
        params (string Name, string Value)[] headers)
    {
        var response = new HttpResponseMessage(status) { Content = new StringContent(json, Encoding.UTF8, "application/json") };
        foreach (var (name, value) in headers) response.Headers.TryAddWithoutValidation(name, value);
        return response;
    }

    private static HttpResponseMessage EmptyResponse(HttpStatusCode status, params (string Name, string Value)[] headers)
    {
        var response = new HttpResponseMessage(status);
        foreach (var (name, value) in headers) response.Headers.TryAddWithoutValidation(name, value);
        return response;
    }

    private static HttpResponseMessage BinaryResponse(byte[] body, HttpStatusCode status = HttpStatusCode.OK)
        => new(status) { Content = new ByteArrayContent(body) };

    private static void AssertBoothHeaders(Captured request, bool authenticated = true, string component = "supervisor",
        string version = "1.4.27", string token = "tok_test")
    {
        Assert.Equal(version, request.Header("Bykami-Booth-Version"));
        Assert.Equal(component, request.Header("Bykami-Booth-Component"));
        Assert.Equal($"bykami-booth/{version}", request.Header("User-Agent"));
        if (authenticated) Assert.Equal($"Bearer {token}", request.Header("Authorization"));
        else Assert.False(request.HasHeader("Authorization"));
    }

    [Fact]
    public async Task EnrollSendsContractAndParsesEnrollment()
    {
        var handler = new Handler(_ => JsonResponse(CloudFixtures.EnrollResponseJson));
        var result = await Client(handler).EnrollAsync("abcdefgh", Machine, TestContext.Current.CancellationToken);
        var request = Assert.Single(handler.Requests);
        Assert.Equal("https://app.bykami.id", BoothApiOptions.DefaultBaseUrl);
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/enroll", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request, authenticated: false);
        Assert.StartsWith("application/json", request.Header("Content-Type"));
        Assert.StartsWith("enroll-", request.Header("Idempotency-Key"));
        Assert.False(request.HasHeader("If-None-Match"));
        var body = JsonNode.Parse(request.Text)!;
        Assert.Equal("abcdefgh", body["code"]!.GetValue<string>());
        Assert.Equal(2, body.AsObject().Count);
        Assert.Equal(3, body["machine"]!.AsObject().Count);
        Assert.Equal("booth-pc-1", body["machine"]!["name"]!.GetValue<string>());
        Assert.Equal("26100", body["machine"]!["windows_build"]!.GetValue<string>());
        Assert.Equal("machine-fingerprint", body["machine"]!["fingerprint"]!.GetValue<string>());
        Assert.Equal("bth_01", result.BoothId);
        Assert.Equal("tok_enrolled", result.Token);
        Assert.Equal("out_1", result.Outlet.Id);
        Assert.Equal("jajag", result.Outlet.Code);
        Assert.Equal("Asia/Jakarta", result.Outlet.Timezone);
        Assert.Equal("Jajag #1", result.Outlet.Name);
        Assert.Equal("Jl. Jajag", result.Outlet.Address);
        Assert.Equal(-7.8, result.Outlet.Latitude);
        Assert.Equal(110.4, result.Outlet.Longitude);
        Assert.True(result.Outlet.Active);
        Assert.NotNull(result.ServerTime);
        Assert.Equal(new DateTimeOffset(2026, 12, 19, 4, 0, 0, TimeSpan.Zero).AddTicks(1234567), result.ServerTime.Value);
    }

    [Fact]
    public async Task EnrollErrorEnvelopeAndGoneAreTyped()
    {
        var handler = new Handler(_ => JsonResponse("""{"error":"code expired or used"}""", HttpStatusCode.Gone));
        var error = await Assert.ThrowsAsync<BoothApiException>(
            () => Client(handler).EnrollAsync("ABCDEFGH", Machine, TestContext.Current.CancellationToken));
        Assert.Equal(HttpStatusCode.Gone, error.StatusCode);
        Assert.Equal("code expired or used", error.Error);
        Assert.Null(error.Code);
        Assert.Contains("410", error.Message);
    }

    [Fact]
    public async Task HeartbeatSendsPlanPayloadAndParsesFullResponse()
    {
        var handler = new Handler(_ => JsonResponse(CloudFixtures.HeartbeatResponseJson));
        var result = await Client(handler).HeartbeatAsync(CloudFixtures.Heartbeat(), TestContext.Current.CancellationToken);
        var request = Assert.Single(handler.Requests);
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/heartbeat", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request);
        Assert.StartsWith("application/json", request.Header("Content-Type"));
        Assert.False(request.HasHeader("Idempotency-Key"));
        Assert.True(JsonNode.DeepEquals(JsonNode.Parse(CloudFixtures.HeartbeatRequestJson), JsonNode.Parse(request.Text)),
            request.Text);
        Assert.NotNull(result.ServerTime);
        Assert.Equal(new DateTimeOffset(2027, 1, 10, 8, 0, 5, TimeSpan.Zero).AddTicks(9876543), result.ServerTime.Value);
        Assert.Equal(30, result.HeartbeatIntervalS!.Value);
        Assert.Equal("1.3.0", result.MinVersion);
        Assert.Equal("bth_01", result.Booth.Id);
        Assert.Equal("Jajag #1", result.Booth.Name);
        Assert.Equal("lantai 1", result.Booth.Placement);
        Assert.Equal("out_1", result.Booth.Outlet.Id);
        Assert.Equal("jajag", result.Booth.Outlet.Code);
        Assert.Equal("Asia/Jakarta", result.Booth.Outlet.Timezone);
        Assert.Equal("Jajag #1", result.Booth.Outlet.Name);
        Assert.Equal("Jl. Jajag", result.Booth.Outlet.Address);
        Assert.Equal(-7.8, result.Booth.Outlet.Latitude);
        Assert.Equal(110.4, result.Booth.Outlet.Longitude);
        Assert.True(result.Booth.Outlet.Active);
        Assert.Equal(43, result.ConfigVersion);
        Assert.NotNull(result.Release);
        Assert.Equal("1.4.28", result.Release.Version);
        Assert.Equal("e30=", result.Release.ManifestB64);
        Assert.Equal("c2ln", result.Release.SignatureB64);
        Assert.Equal(new[] { "https://github.com/yudhabhaktin/bykami/releases/download/booth-v1.4.28/bykami-booth-1.4.28-win-x64.zip" },
            result.Release.Urls);
        Assert.False(result.Release.Urgent);
        var vendor = Assert.Single(result.Vendor);
        Assert.Equal("canon-edsdk", vendor.Name);
        Assert.Equal("13.21.10", vendor.Version);
        Assert.Equal("abc", vendor.Sha256);
        var command = Assert.Single(result.Commands);
        Assert.Equal("cmd_1", command.Id);
        Assert.Equal("restart_app", command.Kind);
        Assert.True(JsonNode.DeepEquals(JsonNode.Parse("""{"force":true}"""), JsonNode.Parse(command.Args.GetRawText())));
        Assert.Equal(new DateTimeOffset(2027, 1, 10, 9, 0, 0, TimeSpan.Zero), command.ExpiresAt);
    }

    [Fact]
    public async Task HeartbeatAllowsNullReleaseAndReadsServerTimeHeaderFallback()
    {
        var json = """
            {
              "heartbeat_interval_s": 60,
              "min_version": "",
              "booth": {
                "id": "bth_01",
                "name": "Jajag #1",
                "placement": "",
                "outlet": {
                  "id": "out_1",
                  "code": "jajag",
                  "timezone": "Asia/Jakarta",
                  "name": "Jajag #1",
                  "address": "",
                  "latitude": 0,
                  "longitude": 0,
                  "active": false
                }
              },
              "config_version": 0,
              "release": null,
              "vendor": [],
              "commands": []
            }
            """;
        var handler = new Handler(_ => JsonResponse(json, headers: [("Bykami-Server-Time", "2027-01-10T08:00:05Z")]));
        var result = await Client(handler).HeartbeatAsync(CloudFixtures.Heartbeat(), TestContext.Current.CancellationToken);
        Assert.Equal(Stamp.AddSeconds(5), result.ServerTime);
        Assert.Null(result.Release);
        Assert.Empty(result.Vendor);
        Assert.Empty(result.Commands);
        Assert.Equal("", result.MinVersion);
        Assert.False(result.Booth.Outlet.Active);
    }

    [Fact]
    public async Task ConfigFetchesWithEtagAndHandlesNotModified()
    {
        const string configJson = """{"version": 42, "outlet": {"id": "out_1"}}""";
        var responses = new Queue<HttpResponseMessage>(
        [
            JsonResponse(configJson, headers: [("ETag", "\"42\""), ("Bykami-Server-Time", "2027-01-10T08:00:00Z")]),
            EmptyResponse(HttpStatusCode.NotModified, ("ETag", "\"42\""), ("Bykami-Server-Time", "2027-01-10T08:00:03Z"))
        ]);
        var handler = new Handler(_ => responses.Dequeue());
        var client = Client(handler);
        var first = await client.GetConfigAsync(ct: TestContext.Current.CancellationToken);
        var firstRequest = handler.Requests[0];
        Assert.Equal(HttpMethod.Get, firstRequest.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/config", firstRequest.Uri.AbsoluteUri);
        AssertBoothHeaders(firstRequest);
        Assert.False(firstRequest.HasHeader("If-None-Match"));
        Assert.False(first.NotModified);
        Assert.Equal("\"42\"", first.ETag);
        Assert.Equal(42, first.Version);
        Assert.Equal(configJson, first.RawJson);
        Assert.Equal(Stamp, first.ServerTime);
        var second = await client.GetConfigAsync("\"42\"", TestContext.Current.CancellationToken);
        var secondRequest = handler.Requests[1];
        Assert.Equal("\"42\"", secondRequest.Header("If-None-Match"));
        AssertBoothHeaders(secondRequest);
        Assert.True(second.NotModified);
        Assert.Equal("\"42\"", second.ETag);
        Assert.Equal(42, second.Version);
        Assert.Null(second.RawJson);
        Assert.Equal(Stamp.AddSeconds(3), second.ServerTime);
    }

    [Fact]
    public async Task ConfigDerivesVersionFromDocumentWhenEtagIsMissing()
    {
        var handler = new Handler(_ => JsonResponse("""{"version":7,"texts":{"welcome":"Halo"}}""",
            headers: [("Bykami-Server-Time", "2027-01-10T08:00:00Z")]));
        var result = await Client(handler).GetConfigAsync(ct: TestContext.Current.CancellationToken);
        Assert.False(result.NotModified);
        Assert.Equal("\"7\"", result.ETag);
        Assert.Equal(7, result.Version);
        Assert.Equal("""{"version":7,"texts":{"welcome":"Halo"}}""", result.RawJson);
        Assert.Equal(Stamp, result.ServerTime);
    }

    [Fact]
    public async Task UpgradeRequiredAndEnvelopeCodesAreTyped()
    {
        var upgradeHandler = new Handler(_ => JsonResponse(
            """{"error":"booth update required","code":"upgrade_required"}""", HttpStatusCode.UpgradeRequired));
        var upgrade = await Assert.ThrowsAsync<BoothUpgradeRequiredException>(
            () => Client(upgradeHandler).GetConfigAsync(ct: TestContext.Current.CancellationToken));
        Assert.Equal(HttpStatusCode.UpgradeRequired, upgrade.StatusCode);
        Assert.Equal("booth update required", upgrade.Error);
        Assert.Equal("upgrade_required", upgrade.Code);
        var statusOnly = new Handler(_ => JsonResponse("""{"error":"booth update required"}""", HttpStatusCode.UpgradeRequired));
        var typed = await Assert.ThrowsAsync<BoothUpgradeRequiredException>(
            () => Client(statusOnly).HeartbeatAsync(CloudFixtures.Heartbeat(), TestContext.Current.CancellationToken));
        Assert.Equal("upgrade_required", typed.Code);
    }

    [Fact]
    public async Task EventsPostsBatchWithIdempotencyAndParsesResponse()
    {
        var at = new DateTimeOffset(2026, 12, 19, 4, 0, 0, TimeSpan.Zero);
        var events = new BoothEvent[]
        {
            new("evt_1", "print.done", at, new Dictionary<string, object> { ["copies"] = 2, ["layout"] = "4r" }, "ses_1"),
            new("evt_2", "app.started", at, new Dictionary<string, object>())
        };
        var handler = new Handler(_ => JsonResponse(
            """{"accepted":["evt_1"],"duplicates":["evt_2"],"server_time":"2026-12-19T04:00:02.500000001Z"}"""));
        var client = Client(handler);
        var first = await client.PostEventsAsync(events, TestContext.Current.CancellationToken);
        var second = await client.PostEventsAsync(events, TestContext.Current.CancellationToken);
        Assert.Equal(2, handler.Requests.Count);
        var request = handler.Requests[0];
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/events", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request);
        Assert.StartsWith("application/json", request.Header("Content-Type"));
        Assert.StartsWith("events-", request.Header("Idempotency-Key"));
        Assert.Equal(request.Header("Idempotency-Key"), handler.Requests[1].Header("Idempotency-Key"));
        Assert.Equal(request.Text, handler.Requests[1].Text);
        var body = JsonNode.Parse(request.Text)!;
        var list = body["events"]!.AsArray();
        Assert.Equal(2, list.Count);
        var one = list[0]!.AsObject();
        Assert.Equal("evt_1", one["id"]!.GetValue<string>());
        Assert.Equal("print.done", one["kind"]!.GetValue<string>());
        Assert.Equal("2026-12-19T04:00:00Z", one["at"]!.GetValue<string>());
        Assert.Equal("ses_1", one["session_id"]!.GetValue<string>());
        Assert.Equal(2, one["data"]!["copies"]!.GetValue<int>());
        Assert.Equal("4r", one["data"]!["layout"]!.GetValue<string>());
        var two = list[1]!.AsObject();
        Assert.False(two.ContainsKey("session_id"));
        Assert.Empty(two["data"]!.AsObject());
        Assert.Equal(new[] { "evt_1" }, first.Accepted);
        Assert.Equal(new[] { "evt_2" }, first.Duplicates);
        Assert.Equal(new DateTimeOffset(2026, 12, 19, 4, 0, 2, TimeSpan.Zero).AddTicks(5000000), first.ServerTime);
        Assert.Equal(first.ServerTime, second.ServerTime);
    }

    [Fact]
    public async Task EventsErrorEnvelopeMapsCode()
    {
        var handler = new Handler(_ => JsonResponse("""{"error":"outlet mismatch","code":"outlet_mismatch"}""",
            HttpStatusCode.Conflict));
        var error = await Assert.ThrowsAsync<BoothApiException>(
            () => Client(handler).PostEventsAsync([], TestContext.Current.CancellationToken));
        Assert.Equal(HttpStatusCode.Conflict, error.StatusCode);
        Assert.Equal("outlet mismatch", error.Error);
        Assert.Equal("outlet_mismatch", error.Code);
    }

    [Fact]
    public async Task DiagnosticsPostsMultipartAndValidatesBundle()
    {
        byte[] bundle = [0x50, 0x4b, 0x03, 0x04, 0x10, 0x00, 0xab];
        var handler = new Handler(_ => JsonResponse(
            """{"command_id":"cmd_diag_1","server_time":"2027-01-10T08:00:01Z"}"""));
        var client = Client(handler);
        var result = await client.PostDiagnosticsAsync("cmd_diag_1", bundle, TestContext.Current.CancellationToken);
        var request = Assert.Single(handler.Requests);
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/diagnostics", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request);
        Assert.Equal("cmd_diag_1", request.Header("Idempotency-Key"));
        Assert.StartsWith("multipart/form-data; boundary=", request.Header("Content-Type"));
        var text = Encoding.UTF8.GetString(request.Body);
        Assert.Contains("name=command_id", text);
        Assert.Contains("cmd_diag_1", text);
        Assert.Contains("name=bundle", text);
        Assert.Contains("bundle.zip", text);
        Assert.True(request.Body.AsSpan().IndexOf(bundle) >= 0);
        Assert.Equal("cmd_diag_1", result.CommandId);
        Assert.Equal(Stamp.AddSeconds(1), result.ServerTime);
        await Assert.ThrowsAsync<ArgumentOutOfRangeException>(
            () => client.PostDiagnosticsAsync("cmd_diag_1", [], TestContext.Current.CancellationToken));
        await Assert.ThrowsAsync<ArgumentOutOfRangeException>(
            () => client.PostDiagnosticsAsync("cmd_diag_1", new byte[BoothApiClient.MaxDiagnosticsBytes + 1],
                TestContext.Current.CancellationToken));
        Assert.Single(handler.Requests);
    }

    [Fact]
    public async Task NetworkTimeoutAndCancellationAreTyped()
    {
        var ct = TestContext.Current.CancellationToken;
        var offline = new Handler(_ => throw new HttpRequestException("offline"));
        var network = await Assert.ThrowsAsync<BoothApiTransportException>(
            () => Client(offline).HeartbeatAsync(CloudFixtures.Heartbeat(), ct));
        Assert.False(network.TimedOut);
        Assert.IsType<HttpRequestException>(network.InnerException);

        var slow = new Handler(async (_, token) =>
        {
            await Task.Delay(Timeout.InfiniteTimeSpan, token);
            return new HttpResponseMessage(HttpStatusCode.OK);
        });
        using var timedOutHttp = new HttpClient(slow) { Timeout = TimeSpan.FromMilliseconds(20) };
        var slowClient = new BoothApiClient(timedOutHttp, new BoothApiOptions
        {
            Version = "1.4.27",
            Component = BoothComponent.App,
            TokenProvider = () => "tok_test"
        });
        var timeout = await Assert.ThrowsAsync<BoothApiTransportException>(() => slowClient.GetConfigAsync(ct: ct));
        Assert.True(timeout.TimedOut);

        using var canceled = new CancellationTokenSource();
        canceled.Cancel();
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => slowClient.GetConfigAsync(null, canceled.Token));
    }

    [Fact]
    public async Task MissingTokenAndMalformedResponsesFailWithoutRetry()
    {
        var ct = TestContext.Current.CancellationToken;
        var noTokenHandler = new Handler(_ => JsonResponse("{}"));
        await Assert.ThrowsAsync<InvalidOperationException>(
            () => Client(noTokenHandler, token: null).GetConfigAsync(ct: ct));
        Assert.Empty(noTokenHandler.Requests);

        var malformed = new Handler(_ => JsonResponse("not json"));
        await Assert.ThrowsAsync<BoothApiProtocolException>(
            () => Client(malformed).HeartbeatAsync(CloudFixtures.Heartbeat(), ct));

        var missingOutlet = new Handler(_ => JsonResponse(
            """{"server_time":"2026-12-19T04:00:00Z","booth_id":"bth_01","token":"tok","outlet":null}"""));
        await Assert.ThrowsAsync<BoothApiProtocolException>(
            () => Client(missingOutlet).EnrollAsync("ABCDEFGH", Machine, ct));
    }

    [Fact]
    public async Task FramesManifestReturnsRawJsonWithBearerAndBoothHeaders()
    {
        const string manifest = """
            {"server_time":"2027-01-10T08:00:00Z","frames":[{"id":"wisuda-2026","name":"Wisuda 2026","layout":"4r","cells":[{"x":0,"y":0,"w":1200,"h":1800}],"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}
            """;
        var handler = new Handler(_ => JsonResponse(manifest));
        var raw = await Client(handler, component: BoothComponent.App).GetFramesAsync(TestContext.Current.CancellationToken);
        Assert.Equal(manifest, raw);
        var request = Assert.Single(handler.Requests);
        Assert.Equal(HttpMethod.Get, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/frames", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request, component: "app");
        Assert.False(request.HasHeader("Idempotency-Key"));
    }

    [Fact]
    public async Task FrameArtworkDownloadsBytesAndMapsErrorsToTypedExceptions()
    {
        byte[] png = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];
        int calls = 0;
        var handler = new Handler(_ => ++calls switch
        {
            1 => BinaryResponse(png),
            2 => JsonResponse("""{"error":"no such frame"}""", HttpStatusCode.NotFound),
            3 => JsonResponse("""{"error":"boom"}""", HttpStatusCode.InternalServerError),
            _ => throw new InvalidOperationException()
        });
        var client = Client(handler, component: BoothComponent.App);
        var ct = TestContext.Current.CancellationToken;
        Assert.Equal(png, await client.DownloadFrameAsync("wisuda-2026", ct));
        var request = handler.Requests[0];
        Assert.Equal(HttpMethod.Get, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/frames/wisuda-2026", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request, component: "app");
        Assert.False(request.HasHeader("Idempotency-Key"));

        var missing = await Assert.ThrowsAsync<BoothApiException>(() => client.DownloadFrameAsync("wisuda-2026", ct));
        Assert.Equal(HttpStatusCode.NotFound, missing.StatusCode);
        Assert.Equal("no such frame", missing.Error);
        var server = await Assert.ThrowsAsync<BoothApiException>(() => client.DownloadFrameAsync("wisuda-2026", ct));
        Assert.Equal(HttpStatusCode.InternalServerError, server.StatusCode);
        Assert.Equal("boom", server.Error);
        Assert.Equal(3, handler.Requests.Count);
    }

    [Fact]
    public async Task ReportTemplatesSendsSnakeCaseDesignsAndParsesWant()
    {
        var designs = new[]
        {
            new TemplateDesign("gacoan-1-taplak", "Taplak Gacoan", "4r",
                [new Cell(624, 147, 560, 385), new Cell(22, 377, 560, 385)],
                "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", [1, 2, 3]),
            new TemplateDesign("polos", "Tanpa Overlay", "6x8", [new Cell(0, 0, 1800, 2400)], "", null)
        };
        int calls = 0;
        var handler = new Handler(_ => ++calls switch
        {
            1 => JsonResponse("""{"want":["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","unknown"]}"""),
            2 => JsonResponse("{}"),
            _ => throw new InvalidOperationException()
        });
        var client = Client(handler, component: BoothComponent.App, token: "tok_app");
        var ct = TestContext.Current.CancellationToken;
        var want = await client.ReportTemplatesAsync("jajag", designs, ct);
        Assert.Equal(new[] { "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "unknown" }, want);
        var request = handler.Requests[0];
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/templates", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request, component: "app", token: "tok_app");
        Assert.StartsWith("application/json", request.Header("Content-Type"));
        Assert.False(request.HasHeader("Idempotency-Key"));
        var body = JsonNode.Parse(request.Text)!;
        Assert.Equal("jajag", body["outlet"]!.GetValue<string>());
        var templates = body["templates"]!.AsArray();
        Assert.Equal(2, templates.Count);
        var first = templates[0]!.AsObject();
        Assert.Equal("gacoan-1-taplak", first["id"]!.GetValue<string>());
        Assert.Equal("Taplak Gacoan", first["name"]!.GetValue<string>());
        Assert.Equal("4r", first["layout"]!.GetValue<string>());
        Assert.Equal("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", first["sha256"]!.GetValue<string>());
        Assert.False(first.ContainsKey("png"));
        var cells = first["cells"]!.AsArray();
        Assert.Equal(2, cells.Count);
        var cell = cells[0]!.AsObject();
        Assert.Equal(624, cell["x"]!.GetValue<int>());
        Assert.Equal(147, cell["y"]!.GetValue<int>());
        Assert.Equal(560, cell["w"]!.GetValue<int>());
        Assert.Equal(385, cell["h"]!.GetValue<int>());
        Assert.Equal(4, cell.Count);
        var second = templates[1]!.AsObject();
        Assert.Equal("polos", second["id"]!.GetValue<string>());
        Assert.Equal("", second["sha256"]!.GetValue<string>());

        var emptyWant = await client.ReportTemplatesAsync("jajag", [], ct);
        Assert.Empty(emptyWant);
        var secondRequest = handler.Requests[1];
        Assert.Contains("\"templates\":[]", secondRequest.Text);
        Assert.Equal(2, handler.Requests.Count);
    }

    [Fact]
    public async Task TemplateArtUploadsPngBytesAndRequiresNoContent()
    {
        string sha = new('b', 64);
        byte[] png = [0x89, 0x50, 0x4e, 0x47, 0x00, 0xff];
        int calls = 0;
        var handler = new Handler(_ => ++calls switch
        {
            1 => EmptyResponse(HttpStatusCode.NoContent),
            2 => JsonResponse("""{"error":"artwork does not match its hash"}""", HttpStatusCode.BadRequest),
            3 => EmptyResponse(HttpStatusCode.OK),
            _ => throw new InvalidOperationException()
        });
        var client = Client(handler, component: BoothComponent.App);
        var ct = TestContext.Current.CancellationToken;
        await client.PutTemplateArtAsync(sha, png, ct);
        var request = handler.Requests[0];
        Assert.Equal(HttpMethod.Put, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/templates/art/" + sha, request.Uri.AbsoluteUri);
        AssertBoothHeaders(request, component: "app");
        Assert.Equal("image/png", request.Header("Content-Type"));
        Assert.Equal(png, request.Body);
        Assert.False(request.HasHeader("Idempotency-Key"));

        var mismatch = await Assert.ThrowsAsync<BoothApiException>(() => client.PutTemplateArtAsync(sha, png, ct));
        Assert.Equal(HttpStatusCode.BadRequest, mismatch.StatusCode);
        Assert.Equal("artwork does not match its hash", mismatch.Error);
        await Assert.ThrowsAsync<BoothApiException>(() => client.PutTemplateArtAsync(sha, png, ct));
        Assert.Equal(3, handler.Requests.Count);
    }

    [Fact]
    public async Task AppComponentUsesCustomBaseUrlAndToken()
    {
        var handler = new Handler(_ => JsonResponse(CloudFixtures.HeartbeatResponseJson));
        var client = new BoothApiClient(new HttpClient(handler), new BoothApiOptions
        {
            BaseUrl = new Uri("https://staging.example.test/prefix"),
            Version = "1.4.27",
            Component = BoothComponent.App,
            TokenProvider = () => "tok_app"
        });
        await client.HeartbeatAsync(CloudFixtures.Heartbeat(), TestContext.Current.CancellationToken);
        var request = Assert.Single(handler.Requests);
        Assert.Equal("https://staging.example.test/prefix/v1/booth/heartbeat", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request, component: "app", token: "tok_app");
    }
}
