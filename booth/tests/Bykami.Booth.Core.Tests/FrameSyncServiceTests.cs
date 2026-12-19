using System.Globalization;
using System.Net;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Cloud;

public class FrameSyncServiceTests : Fixture
{
    private const string Token = "tok_test";
    private const string OutletCode = "jajag";
    private static readonly Cell[] Cells = [new(10, 20, 100, 200)];

    private sealed record Captured(HttpMethod Method, string Path, IReadOnlyDictionary<string, string> Headers, byte[] Body)
    {
        public string Text => Encoding.UTF8.GetString(Body);
        public string Header(string name) => Headers[name];
    }

    private sealed class Handler : HttpMessageHandler
    {
        private readonly Func<Captured, HttpResponseMessage> respond;

        public Handler(Func<Captured, HttpResponseMessage> respond) => this.respond = respond;
        public List<Captured> Requests { get; } = [];

        protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,
            CancellationToken cancellationToken)
        {
            var headers = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase);
            foreach (var header in request.Headers) headers[header.Key] = string.Join(",", header.Value);
            byte[] body = [];
            if (request.Content is not null)
            {
                foreach (var header in request.Content.Headers) headers[header.Key] = string.Join(",", header.Value);
                body = await request.Content.ReadAsByteArrayAsync(cancellationToken);
            }
            var captured = new Captured(request.Method, request.RequestUri!.AbsolutePath, headers, body);
            Requests.Add(captured);
            return respond(captured);
        }
    }

    private sealed record FrameSpec(string Id, string Name, string Layout, Cell[] Cells, byte[] Art);

    private static string Sha(byte[] bytes) => Convert.ToHexStringLower(SHA256.HashData(bytes));

    private static string ManifestJson(DateTimeOffset serverTime, params FrameSpec[] frames) =>
        JsonSerializer.Serialize(new
        {
            server_time = serverTime.UtcDateTime.ToString("yyyy-MM-dd'T'HH:mm:ss'Z'", CultureInfo.InvariantCulture),
            frames = frames.Select(frame => new
            {
                id = frame.Id,
                name = frame.Name,
                layout = frame.Layout,
                cells = frame.Cells.Select(cell => new { x = cell.X, y = cell.Y, w = cell.W, h = cell.H }).ToArray(),
                sha256 = Sha(frame.Art)
            }).ToArray()
        });

    private static HttpResponseMessage Json(string json, HttpStatusCode status = HttpStatusCode.OK)
        => new(status) { Content = new StringContent(json, Encoding.UTF8, "application/json") };

    private static HttpResponseMessage Bytes(byte[] bytes)
        => new(HttpStatusCode.OK) { Content = new ByteArrayContent(bytes) };

    private static void WriteTemplate(string directory, string id, string name, string layout,
        Cell[] cells, byte[]? overlay, byte[]? art = null)
    {
        string folder = Path.Combine(directory, id);
        Directory.CreateDirectory(folder);
        string json = JsonSerializer.Serialize(new
        {
            name,
            layout,
            overlay = overlay is null ? null : "frame.png",
            cells = cells.Select(cell => new { x = cell.X, y = cell.Y, w = cell.W, h = cell.H }).ToArray()
        });
        File.WriteAllText(Path.Combine(folder, "template.json"), json);
        if (overlay is not null) File.WriteAllBytes(Path.Combine(folder, "frame.png"), overlay);
    }

    private FrameSyncService Service(Handler handler, Func<BoothCredential?>? credential = null,
        Func<IReadOnlyList<TemplateEntry>>? builtin = null, List<string>? log = null)
    {
        var client = new BoothApiClient(new HttpClient(handler), new BoothApiOptions
        {
            Version = "1.4.27",
            Component = BoothComponent.App,
            TokenProvider = () => Token
        });
        return new FrameSyncService(
            client,
            PathOf("data"),
            PathOf("config"),
            credential ?? (() => new BoothCredential("bth_01", Token,
                new CredentialOutlet("out_1", OutletCode, "Asia/Jakarta"),
                new DateTimeOffset(2027, 1, 10, 0, 0, 0, TimeSpan.Zero))),
            builtin,
            log is null ? null : log.Add,
            Time);
    }

    [Fact]
    public async Task FirstSyncInstallsFramesAndReportsMergedSetWithWantedArtworkOnce()
    {
        var ct = TestContext.Current.CancellationToken;
        byte[] builtinOnlyArt = [60, 61];
        byte[] builtinSharedArt = [10, 11, 12];
        byte[] localSharedArt = [50, 51];
        byte[] localArt = [30, 31];
        byte[] syncedArt = [1, 2, 3, 4];
        byte[] syncedSharedArt = [40, 41];

        string builtinDir = PathOf("builtin");
        WriteTemplate(builtinDir, "builtin-only", "Builtin Only", "4r", Cells, builtinOnlyArt, builtinOnlyArt);
        WriteTemplate(builtinDir, "shared", "Builtin Shared", "4r", Cells, builtinSharedArt, builtinSharedArt);
        string localDir = PathOf("config/templates");
        WriteTemplate(localDir, "shared", "Local Shared", "4r", [new Cell(5, 6, 7, 8)], localSharedArt, localSharedArt);
        WriteTemplate(localDir, "wisuda-lokal", "Wisuda Lokal", "4r", [new Cell(3, 4, 50, 60)], localArt, localArt);
        WriteTemplate(localDir, "polos", "Polos", "4r", [new Cell(0, 0, 100, 100)], null);
        var builtin = TemplateCatalog.LoadDirectory(builtinDir);
        string syncedSharedHash = Sha(syncedSharedArt);
        string builtinOnlyHash = Sha(builtinOnlyArt);
        string localHash = Sha(localArt);
        string manifest = ManifestJson(Time.GetUtcNow(),
            new FrameSpec("shared", "Synced Shared", "4r", Cells, syncedSharedArt),
            new FrameSpec("cloud-1", "Cloud One", "4r", Cells, syncedArt));
        var artwork = new Dictionary<string, byte[]>
        {
            ["shared"] = syncedSharedArt,
            ["cloud-1"] = syncedArt
        };
        string wantJson = JsonSerializer.Serialize(new
        {
            want = new[] { builtinOnlyHash, localHash, "unknown-hash" }
        });
        var handler = new Handler(request =>
        {
            if (request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames") return Json(manifest);
            if (request.Method == HttpMethod.Get && request.Path.StartsWith("/v1/booth/frames/", StringComparison.Ordinal))
            {
                string id = request.Path["/v1/booth/frames/".Length..];
                return artwork.TryGetValue(id, out byte[]? bytes)
                    ? Bytes(bytes)
                    : Json("""{"error":"no such frame"}""", HttpStatusCode.NotFound);
            }
            if (request.Method == HttpMethod.Post && request.Path == "/v1/booth/templates")
                return Json(wantJson);
            if (request.Method == HttpMethod.Put && request.Path.StartsWith("/v1/booth/templates/art/", StringComparison.Ordinal))
            {
                string sum = request.Path["/v1/booth/templates/art/".Length..];
                Assert.Equal(Sha(request.Body), sum);
                Assert.Equal("image/png", request.Header("Content-Type"));
                return new HttpResponseMessage(HttpStatusCode.NoContent);
            }
            return Json("""{"error":"unexpected"}""", HttpStatusCode.NotFound);
        });
        var service = Service(handler, builtin: () => builtin);

        var first = await service.SyncAsync(ct);
        Assert.False(first.Skipped);
        Assert.True(first.Ok, first.Error);
        Assert.True(first.Changed);
        Assert.True(first.ReportOk, first.ReportError);
        Assert.Equal(2, first.Uploaded);
        Assert.Null(first.Error);
        Assert.Equal(first, service.LastResult);
        Assert.Equal(first.At, service.LastSyncAt);

        string dataRoot = PathOf("data");
        Assert.Equal(syncedArt, File.ReadAllBytes(Path.Combine(dataRoot, "frames", "cloud-1", "frame.png")));
        Assert.Equal(syncedSharedArt, File.ReadAllBytes(Path.Combine(dataRoot, "frames", "shared", "frame.png")));
        var syncedTemplate = JsonNode.Parse(
            File.ReadAllText(Path.Combine(dataRoot, "frames", "cloud-1", "template.json")))!.AsObject();
        Assert.Equal("Cloud One", syncedTemplate["name"]!.GetValue<string>());
        Assert.Equal("4r", syncedTemplate["layout"]!.GetValue<string>());
        Assert.Equal("frame.png", syncedTemplate["overlay"]!.GetValue<string>());
        var syncedCells = syncedTemplate["cells"]!.AsArray();
        Assert.Single(syncedCells);
        Assert.Equal(10, syncedCells[0]!["x"]!.GetValue<int>());
        Assert.Equal(20, syncedCells[0]!["y"]!.GetValue<int>());
        Assert.Equal(100, syncedCells[0]!["w"]!.GetValue<int>());
        Assert.Equal(200, syncedCells[0]!["h"]!.GetValue<int>());

        var reports = handler.Requests.Where(request => request.Method == HttpMethod.Post).ToList();
        Assert.Single(reports);
        var reportBody = JsonNode.Parse(reports[0].Text)!;
        Assert.Equal(OutletCode, reportBody["outlet"]!.GetValue<string>());
        Assert.Equal("Bearer " + Token, reports[0].Header("Authorization"));
        Assert.Equal("1.4.27", reports[0].Header("Bykami-Booth-Version"));
        Assert.Equal("app", reports[0].Header("Bykami-Booth-Component"));
        Assert.Equal("bykami-booth/1.4.27", reports[0].Header("User-Agent"));
        var designs = reportBody["templates"]!.AsArray()
            .Select(node => node!.AsObject())
            .ToDictionary(node => node["id"]!.GetValue<string>());
        Assert.Equal(5, designs.Count);
        Assert.Equal("Builtin Only", designs["builtin-only"]["name"]!.GetValue<string>());
        Assert.Equal(builtinOnlyHash, designs["builtin-only"]["sha256"]!.GetValue<string>());
        Assert.Equal("Local Shared", designs["shared"]["name"]!.GetValue<string>());
        Assert.Equal(Sha(localSharedArt), designs["shared"]["sha256"]!.GetValue<string>());
        Assert.Equal(5, designs["shared"]["cells"]![0]!["x"]!.GetValue<int>());
        Assert.Equal("Cloud One", designs["cloud-1"]["name"]!.GetValue<string>());
        Assert.Equal(Sha(syncedArt), designs["cloud-1"]["sha256"]!.GetValue<string>());
        Assert.Equal("Wisuda Lokal", designs["wisuda-lokal"]["name"]!.GetValue<string>());
        Assert.Equal(localHash, designs["wisuda-lokal"]["sha256"]!.GetValue<string>());
        Assert.Equal("Polos", designs["polos"]["name"]!.GetValue<string>());
        Assert.Equal("", designs["polos"]["sha256"]!.GetValue<string>());
        Assert.False(designs["polos"].ContainsKey("png"));

        var puts = handler.Requests.Where(request => request.Method == HttpMethod.Put).ToList();
        Assert.Equal(2, puts.Count);
        Assert.Contains(puts, request => request.Path.EndsWith("/" + builtinOnlyHash, StringComparison.Ordinal)
            && request.Body.SequenceEqual(builtinOnlyArt));
        Assert.Contains(puts, request => request.Path.EndsWith("/" + localHash, StringComparison.Ordinal)
            && request.Body.SequenceEqual(localArt));
        Assert.DoesNotContain(puts, request => request.Path.EndsWith("/unknown-hash", StringComparison.Ordinal));
        Assert.Equal(2, handler.Requests.Count(request =>
            request.Method == HttpMethod.Get && request.Path.StartsWith("/v1/booth/frames/", StringComparison.Ordinal)));

        int downloadsAfterFirst = handler.Requests.Count(request =>
            request.Method == HttpMethod.Get && request.Path.StartsWith("/v1/booth/frames/", StringComparison.Ordinal));
        int putsAfterFirst = puts.Count;
        int reportsAfterFirst = reports.Count;

        var second = await service.SyncAsync(ct);
        Assert.False(second.Skipped);
        Assert.True(second.Ok, second.Error);
        Assert.False(second.Changed);
        Assert.True(second.ReportOk, second.ReportError);
        Assert.Equal(0, second.Uploaded);
        Assert.Equal(second, service.LastResult);
        Assert.Equal(downloadsAfterFirst, handler.Requests.Count(request =>
            request.Method == HttpMethod.Get && request.Path.StartsWith("/v1/booth/frames/", StringComparison.Ordinal)));
        Assert.Equal(putsAfterFirst, handler.Requests.Count(request => request.Method == HttpMethod.Put));
        Assert.Equal(reportsAfterFirst + 1,
            handler.Requests.Count(request => request.Method == HttpMethod.Post && request.Path == "/v1/booth/templates"));
        Assert.Equal(2, handler.Requests.Count(request =>
            request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames"));
    }

    [Fact]
    public async Task ChangedArtworkHashIsRedownloaded()
    {
        var ct = TestContext.Current.CancellationToken;
        byte[] art = Encoding.UTF8.GetBytes("old-artwork");
        int downloads = 0;
        var handler = new Handler(request =>
        {
            if (request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames")
                return Json(ManifestJson(Time.GetUtcNow(), new FrameSpec("frame-a", "Frame A", "4r", Cells, art)));
            if (request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames/frame-a")
            {
                downloads++;
                return Bytes(art);
            }
            if (request.Method == HttpMethod.Post && request.Path == "/v1/booth/templates")
                return Json("""{"want":[]}""");
            return Json("""{"error":"unexpected"}""", HttpStatusCode.NotFound);
        });
        var service = Service(handler);
        var first = await service.SyncAsync(ct);
        Assert.True(first.Ok);
        Assert.True(first.Changed);
        Assert.Equal(1, downloads);
        string path = Path.Combine(PathOf("data"), "frames", "frame-a", "frame.png");
        Assert.Equal(Encoding.UTF8.GetBytes("old-artwork"), File.ReadAllBytes(path));

        art = Encoding.UTF8.GetBytes("new-artwork");
        var second = await service.SyncAsync(ct);
        Assert.True(second.Ok, second.Error);
        Assert.True(second.Changed);
        Assert.Equal(2, downloads);
        Assert.Equal(Encoding.UTF8.GetBytes("new-artwork"), File.ReadAllBytes(path));
    }

    [Fact]
    public async Task TamperedArtworkIsRejectedAndPreviousFramesStayInstalled()
    {
        var ct = TestContext.Current.CancellationToken;
        byte[] declared = Encoding.UTF8.GetBytes("good-artwork");
        byte[] served = declared;
        var handler = new Handler(request =>
        {
            if (request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames")
                return Json(ManifestJson(Time.GetUtcNow(), new FrameSpec("frame-a", "Frame A", "4r", Cells, declared)));
            if (request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames/frame-a") return Bytes(served);
            if (request.Method == HttpMethod.Post && request.Path == "/v1/booth/templates")
                return Json("""{"want":[]}""");
            return Json("""{"error":"unexpected"}""", HttpStatusCode.NotFound);
        });
        var log = new List<string>();
        var service = Service(handler, log: log);
        var first = await service.SyncAsync(ct);
        Assert.True(first.Ok);
        string dir = Path.Combine(PathOf("data"), "frames", "frame-a");
        Assert.Equal(declared, File.ReadAllBytes(Path.Combine(dir, "frame.png")));
        string templateJson = File.ReadAllText(Path.Combine(dir, "template.json"));

        declared = Encoding.UTF8.GetBytes("good-artwork-2");
        served = Encoding.UTF8.GetBytes("tampered-bytes");
        var second = await service.SyncAsync(ct);
        Assert.False(second.Ok);
        Assert.False(second.Changed);
        Assert.NotNull(second.Error);
        Assert.Contains("hash", second.Error!, StringComparison.OrdinalIgnoreCase);
        Assert.Contains(log, line => line.Contains("dipertahankan"));
        Assert.Equal(Encoding.UTF8.GetBytes("good-artwork"), File.ReadAllBytes(Path.Combine(dir, "frame.png")));
        Assert.Equal(templateJson, File.ReadAllText(Path.Combine(dir, "template.json")));
        Assert.Empty(Directory.GetDirectories(Path.Combine(PathOf("data")), "frames.stage-*"));
    }

    [Fact]
    public async Task NetworkFailureLeavesInstalledFramesAndNoCredentialIsNoOp()
    {
        var ct = TestContext.Current.CancellationToken;
        byte[] art = Encoding.UTF8.GetBytes("cached-artwork");
        bool offline = false;
        var handler = new Handler(request =>
        {
            if (offline) throw new HttpRequestException("offline");
            if (request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames")
                return Json(ManifestJson(Time.GetUtcNow(), new FrameSpec("frame-a", "Frame A", "4r", Cells, art)));
            if (request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames/frame-a") return Bytes(art);
            if (request.Method == HttpMethod.Post && request.Path == "/v1/booth/templates")
                return Json("""{"want":[]}""");
            return Json("""{"error":"unexpected"}""", HttpStatusCode.NotFound);
        });
        var service = Service(handler);
        var first = await service.SyncAsync(ct);
        Assert.True(first.Ok);
        string path = Path.Combine(PathOf("data"), "frames", "frame-a", "frame.png");
        Assert.Equal(art, File.ReadAllBytes(path));

        offline = true;
        int before = handler.Requests.Count;
        var second = await service.SyncAsync(ct);
        Assert.False(second.Ok);
        Assert.False(second.Changed);
        Assert.NotNull(second.Error);
        Assert.False(second.ReportOk);
        Assert.NotNull(second.ReportError);
        Assert.True(handler.Requests.Count > before);
        Assert.Equal(art, File.ReadAllBytes(path));

        var noCredentialHandler = new Handler(_ => throw new InvalidOperationException("must not be called"));
        var noCredential = new FrameSyncService(
            new BoothApiClient(new HttpClient(noCredentialHandler), new BoothApiOptions
            {
                Version = "1.4.27",
                Component = BoothComponent.App,
                TokenProvider = () => Token
            }),
            PathOf("data-empty"),
            PathOf("config-empty"),
            () => null,
            builtinTemplates: null,
            log: null,
            Time);
        var skipped = await noCredential.SyncAsync(ct);
        Assert.True(skipped.Skipped);
        Assert.False(skipped.Ok);
        Assert.Empty(noCredentialHandler.Requests);
        Assert.Equal(skipped, noCredential.LastResult);
        Assert.False(Directory.Exists(Path.Combine(PathOf("data-empty"), "frames")));
    }

    [Fact]
    public async Task ReportWithNothingOfferedSendsEmptyTemplatesArrayAndIgnoresUnknownWant()
    {
        var ct = TestContext.Current.CancellationToken;
        var handler = new Handler(request =>
        {
            if (request.Method == HttpMethod.Get && request.Path == "/v1/booth/frames")
                return Json(ManifestJson(Time.GetUtcNow()));
            if (request.Method == HttpMethod.Post && request.Path == "/v1/booth/templates")
                return Json("""{"want":["missing-hash"]}""");
            if (request.Method == HttpMethod.Put) throw new InvalidOperationException("unexpected upload");
            return Json("""{"error":"unexpected"}""", HttpStatusCode.NotFound);
        });
        var log = new List<string>();
        var service = Service(handler, builtin: () => [], log: log);
        var result = await service.SyncAsync(ct);
        Assert.True(result.Ok, result.Error);
        Assert.False(result.Changed);
        Assert.True(result.ReportOk, result.ReportError);
        Assert.Equal(0, result.Uploaded);
        var report = Assert.Single(handler.Requests, request => request.Method == HttpMethod.Post);
        Assert.Contains("\"templates\":[]", report.Text);
        Assert.Contains(log, line => line.Contains("missing-hash"));
        Assert.DoesNotContain(handler.Requests, request => request.Method == HttpMethod.Put);
    }
}
