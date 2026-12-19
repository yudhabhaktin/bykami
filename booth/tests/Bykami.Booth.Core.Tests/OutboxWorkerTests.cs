using System.Net;
using System.Text.Json;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Cloud;

public class OutboxWorkerTests : Fixture
{
    private const string Token = "tok_secret_value";
    private const string GalleryToken = "gal_secret_token";
    private const string PutSecret = "put_secret_signature";
    private static readonly string GalleryUrl = $"https://gallery.bykami.id/g/{GalleryToken}";

    private BoothApiClient Client(FakeHttpHandler handler)
        => new(new HttpClient(handler), new BoothApiOptions
        {
            BaseUrl = new Uri("https://app.bykami.id"),
            Version = "1.4.27",
            Component = BoothComponent.App,
            TokenProvider = () => Token
        });

    private OutboxWorker Worker(FakeHttpHandler handler, Action<string>? log = null,
        Random? random = null, Func<bool>? enabled = null)
        => new(Client(handler), Db, Root, log, Time, random ?? new Random(1234), enabled);

    private string StartSession()
    {
        string session = Db.Start("outlet", Catalog.Embedded().Only, new SimPayment(Time));
        Db.MarkPaid(session);
        return session;
    }

    private (string PhotoId, string Hash, string Relative, string Full, byte[] Bytes) AddPhoto(
        string session, string hash, string relative, byte[] bytes, long captured)
    {
        string full = PathOf(relative);
        Directory.CreateDirectory(Path.GetDirectoryName(full)!);
        File.WriteAllBytes(full, bytes);
        Db.Record(new Photo(session, hash, "sessions/" + hash + ".jpg", bytes.Length, 10, 10, captured));
        Db.SetDerived(hash, relative);
        string id = Db.Text("SELECT id FROM photos WHERE content_hash=$0", hash)!;
        return (id, hash, relative, full, bytes);
    }

    private sealed class SuccessCloud
    {
        public FakeHttpHandler Handler { get; }
        public int Galleries, Uploads, Puts, Completes;

        public SuccessCloud()
        {
            Handler = new FakeHttpHandler(request =>
            {
                if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/galleries")
                {
                    Galleries++;
                    return CloudHttp.Json($$"""
                        {"gallery_id":"gal_1","token":"{{GalleryToken}}","url":"{{GalleryUrl}}","expires_at":"2027-02-09T08:00:00Z"}
                        """);
                }
                if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/uploads")
                {
                    Uploads++;
                    string id = "up_" + Uploads;
                    string put = $"https://r2.example.test/put/{id}?X-Amz-Signature={PutSecret}_{Uploads}";
                    return CloudHttp.Json($$"""
                        {"upload_id":"{{id}}","put_url":"{{put}}","expires_in":60}
                        """);
                }
                if (request.Method == HttpMethod.Put && request.Uri.Host == "r2.example.test")
                {
                    Puts++;
                    return CloudHttp.Empty(HttpStatusCode.OK);
                }
                if (request.Method == HttpMethod.Post &&
                    request.Uri.AbsolutePath.StartsWith("/v1/booth/uploads/", StringComparison.Ordinal) &&
                    request.Uri.AbsolutePath.EndsWith("/complete", StringComparison.Ordinal))
                {
                    Completes++;
                    string id = Uri.UnescapeDataString(request.Uri.Segments[^2].TrimEnd('/'));
                    return CloudHttp.Json($$"""
                        {"upload_id":"{{id}}","state":"complete"}
                        """);
                }
                throw new InvalidOperationException("Unexpected request " + request.Method + " " + request.Uri.AbsolutePath);
            });
        }
    }

    [Fact]
    public async Task DevPhotoAndLateClipStayLocalEvenIfProductionOpensTheStore()
    {
        string session = StartSession();
        var photo = AddPhoto(session, "dev", "derived/dev.jpg", [1], Time.Seconds);
        Db.EnqueueDeliveryUploads(session, Root, [photo.Full], true, localOnly: true);
        Db.Record(photo.PhotoId, session, "clips/dev", 2, Time.Seconds);
        File.WriteAllBytes(PathOf("dev.gif"), [1]);
        Db.SetGif(Db.ByPhoto(photo.PhotoId)!.Id, "dev.gif", Time.Seconds);
        var cloud = new SuccessCloud();
        Assert.Equal(2, await Worker(cloud.Handler).FlushOnceAsync(TestContext.Current.CancellationToken));
        Assert.Equal(0, cloud.Galleries);
        Assert.Equal(0, cloud.Uploads);
        Assert.Equal(0, Db.PendingUploads);
    }

    [Fact]
    public async Task FlushUploadsCreatesGalleryOncePutsRawBytesAndAcknowledges()
    {
        string session = StartSession();
        var photo1 = AddPhoto(session, "hash1", "derived/session/a.jpg", [1, 2, 3, 4], 1);
        var photo2 = AddPhoto(session, "hash2", "derived/session/b.jpg", [9, 8, 7], 2);
        byte[] gif = [0x47, 0x49, 0x46, 0x38, 0x39, 0x61];
        Directory.CreateDirectory(PathOf("clips/c1"));
        File.WriteAllBytes(PathOf("clips/c1/movie.gif"), gif);
        Db.Execute("""
            INSERT INTO clips(id,photo_id,session_id,dir,frames,captured_at,gif_path,gif_at)
            VALUES('clip1',$0,$1,'clips/c1',2,$2,'clips/c1/movie.gif',$2)
            """, photo1.PhotoId, session, Time.Seconds);

        int added = Db.EnqueueDeliveryUploads(session, Root,
            [photo1.Full, photo2.Full], includeClips: true);
        Assert.Equal(3, added);
        Assert.Equal(3, Db.PendingUploads);
        Assert.Equal(0, Db.EnqueueDeliveryUploads(session, Root, [photo1.Full, photo2.Full], includeClips: true));
        Assert.Equal(3, Db.PendingUploads);

        string photoPayload = Db.Text("""
            SELECT payload FROM outbox WHERE kind='upload' AND json_extract(payload,'$.path')=$0
            """, "derived/session/a.jpg")!;
        var photoJson = JsonNode.Parse(photoPayload)!.AsObject();
        Assert.Equal(session, photoJson["session_id"]!.GetValue<string>());
        Assert.Equal(photo1.PhotoId, photoJson["photo_id"]!.GetValue<string>());
        Assert.Equal("photo", photoJson["kind"]!.GetValue<string>());
        Assert.Equal("derived/session/a.jpg", photoJson["path"]!.GetValue<string>());
        Assert.Equal("image/jpeg", photoJson["content_type"]!.GetValue<string>());
        Assert.Equal("hash1", photoJson["content_hash"]!.GetValue<string>());

        string clipPayload = Db.Text("""
            SELECT payload FROM outbox WHERE kind='upload' AND json_extract(payload,'$.kind')='clip'
            """)!;
        var clipJson = JsonNode.Parse(clipPayload)!.AsObject();
        Assert.Equal("clips/c1/movie.gif", clipJson["path"]!.GetValue<string>());
        Assert.Equal("image/gif", clipJson["content_type"]!.GetValue<string>());
        Assert.Equal(photo1.PhotoId, clipJson["photo_id"]!.GetValue<string>());

        var cloud = new SuccessCloud();
        var logs = new List<string>();
        var worker = Worker(cloud.Handler, logs.Add);
        var ct = TestContext.Current.CancellationToken;
        Assert.Equal(3, await worker.FlushOnceAsync(ct));
        Assert.Equal(1, cloud.Galleries);
        Assert.Equal(3, cloud.Uploads);
        Assert.Equal(3, cloud.Puts);
        Assert.Equal(3, cloud.Completes);
        Assert.Equal(0, Db.PendingUploads);
        Assert.Equal(0, Db.PendingOutbox);
        Assert.Equal(0, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NULL OR last_error IS NOT NULL"));
        Assert.Equal(Time.Seconds, Db.Number("SELECT uploaded_at FROM photos WHERE content_hash='hash1'"));
        Assert.Equal(Time.Seconds, Db.Number("SELECT uploaded_at FROM photos WHERE content_hash='hash2'"));

        var uploadBodies = cloud.Handler.Requests
            .Where(r => r.Method == HttpMethod.Post && r.Uri.AbsolutePath == "/v1/booth/uploads")
            .Select(r => JsonNode.Parse(r.Text)!.AsObject()).ToList();
        Assert.Contains(uploadBodies, b => b["kind"]!.GetValue<string>() == "clip" &&
            b["sha256"]!.GetValue<string>() == Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(gif)) &&
            b["bytes"]!.GetValue<long>() == gif.Length && b["content_type"]!.GetValue<string>() == "image/gif");
        Assert.Contains(uploadBodies, b => b["photo_id"]!.GetValue<string>() == photo1.PhotoId &&
            b["sha256"]!.GetValue<string>() == Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(photo1.Bytes)));

        var puts = cloud.Handler.Requests.Where(r => r.Method == HttpMethod.Put).ToList();
        Assert.Equal(3, puts.Count);
        var expectedByDigest = new Dictionary<string, (byte[] Bytes, string ContentType)>
        {
            [Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(photo1.Bytes))] = (photo1.Bytes, "image/jpeg"),
            [Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(photo2.Bytes))] = (photo2.Bytes, "image/jpeg"),
            [Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(gif))] = (gif, "image/gif")
        };
        foreach (var put in puts)
        {
            Assert.False(put.HasHeader("Authorization"));
            Assert.False(put.HasHeader("Bykami-Booth-Version"));
            Assert.False(put.HasHeader("Bykami-Booth-Component"));
            Assert.Equal(put.Body.Length.ToString(), put.Header("Content-Length"));
            string digest = Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(put.Body));
            var expected = expectedByDigest[digest];
            Assert.Equal(expected.Bytes, put.Body);
            Assert.Equal(expected.ContentType, put.Header("Content-Type"));
        }
        var galleryRequests = cloud.Handler.Requests
            .Where(r => r.Method == HttpMethod.Post && r.Uri.AbsolutePath == "/v1/booth/galleries")
            .ToList();
        Assert.Single(galleryRequests);
        Assert.Equal($$"""{"session_id":"{{session}}"}""", galleryRequests[0].Text);
        Assert.Equal(10, cloud.Handler.Requests.Count);

        string allLogs = string.Join("\n", logs);
        foreach (string secret in new[] { Token, GalleryToken, GalleryUrl, PutSecret, "r2.example.test" })
            Assert.DoesNotContain(secret, allLogs);
        Assert.Contains("outbox upload sent", allLogs);

        Assert.Equal(0, await worker.FlushOnceAsync(ct));
        Assert.Equal(10, cloud.Handler.Requests.Count);
        Assert.Null(Db.EnqueueUpload(session, photo1.PhotoId, "photo", photo1.Relative, "image/jpeg", photo1.Hash));
    }

    [Fact]
    public async Task FailedUploadRetriesWithFullJitterBackoffAndResumesChain()
    {
        string session = StartSession();
        var photo = AddPhoto(session, "hash1", "derived/session/a.jpg", [1, 2, 3, 4], 1);
        Assert.Equal(1, Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: false));
        int uploads = 0;
        var handler = new FakeHttpHandler(request =>
        {
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/galleries")
                return CloudHttp.Json($$"""
                    {"gallery_id":"gal_1","token":"{{GalleryToken}}","url":"{{GalleryUrl}}","expires_at":"2027-02-09T08:00:00Z"}
                    """);
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/uploads")
            {
                uploads++;
                if (uploads == 1)
                    return CloudHttp.Json("""{"error":"busy"}""", HttpStatusCode.ServiceUnavailable);
                return CloudHttp.Json($$"""
                    {"upload_id":"up_1","put_url":"https://r2.example.test/put/up_1?X-Amz-Signature={{PutSecret}}","expires_in":60}
                    """);
            }
            if (request.Method == HttpMethod.Put)
                return CloudHttp.Empty(HttpStatusCode.OK);
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/uploads/up_1/complete")
                return CloudHttp.Json("""{"upload_id":"up_1","state":"complete"}""");
            throw new InvalidOperationException("unexpected " + request.Method + " " + request.Uri.AbsolutePath);
        });
        var logs = new List<string>();
        var worker = Worker(handler, logs.Add);
        var ct = TestContext.Current.CancellationToken;

        await worker.FlushOnceAsync(ct);
        Assert.Equal(2, handler.Requests.Count);
        Assert.Equal(1, Db.Number("SELECT attempts FROM outbox"));
        Assert.Equal(1, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NULL"));
        Assert.Equal("HTTP 503", Db.Text("SELECT last_error FROM outbox"));
        long nextAt = Db.Number("SELECT next_at FROM outbox");
        Assert.InRange(nextAt, Time.Seconds, Time.Seconds + 1);
        Assert.Equal(0, Db.Number("SELECT count(*) FROM photos WHERE uploaded_at IS NOT NULL"));
        Assert.Equal(1, Db.PendingUploads);
        Assert.Contains("outbox upload retry", string.Join("\n", logs));

        Time.Seconds += 2;
        await worker.FlushOnceAsync(ct);
        Assert.Equal(1, Db.Number("SELECT count(*) FROM outbox WHERE kind='upload' AND sent_at IS NOT NULL"));
        Assert.Equal(1, Db.Number("SELECT attempts FROM outbox"));
        Assert.Null(Db.Text("SELECT last_error FROM outbox"));
        Assert.Equal(Time.Seconds, Db.Number("SELECT uploaded_at FROM photos"));
        Assert.Equal(0, Db.PendingUploads);
        Assert.Equal(1, handler.Requests.Count(r => r.Uri.AbsolutePath == "/v1/booth/galleries"));
        Assert.Equal(2, handler.Requests.Count(r => r.Uri.AbsolutePath == "/v1/booth/uploads"));
        Assert.Equal(1, handler.Requests.Count(r => r.Method == HttpMethod.Put));
        Assert.Equal(1, handler.Requests.Count(r => r.Uri.AbsolutePath.EndsWith("/complete", StringComparison.Ordinal)));
    }

    [Fact]
    public async Task SignedPutFailureRetriesTheIdempotentChain()
    {
        string session = StartSession();
        var photo = AddPhoto(session, "hash1", "derived/session/a.jpg", [4, 3, 2, 1], 1);
        Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: false);
        int puts = 0, uploadPosts = 0, completes = 0;
        var handler = new FakeHttpHandler(request =>
        {
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/galleries")
                return CloudHttp.Json($$"""
                    {"gallery_id":"gal_1","token":"{{GalleryToken}}","url":"{{GalleryUrl}}","expires_at":"2027-02-09T08:00:00Z"}
                    """);
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/uploads")
            {
                uploadPosts++;
                return CloudHttp.Json($$"""
                    {"upload_id":"up_1","put_url":"https://r2.example.test/put/up_1?X-Amz-Signature={{PutSecret}}","expires_in":60}
                    """);
            }
            if (request.Method == HttpMethod.Put)
            {
                puts++;
                return puts == 1
                    ? CloudHttp.Empty(HttpStatusCode.ServiceUnavailable)
                    : CloudHttp.Empty(HttpStatusCode.OK);
            }
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/uploads/up_1/complete")
            {
                completes++;
                return CloudHttp.Json("""{"upload_id":"up_1","state":"complete"}""");
            }
            throw new InvalidOperationException("unexpected " + request.Method + " " + request.Uri.AbsolutePath);
        });
        var worker = Worker(handler);
        var ct = TestContext.Current.CancellationToken;

        await worker.FlushOnceAsync(ct);
        Assert.Equal(1, uploadPosts);
        Assert.Equal(1, puts);
        Assert.Equal(0, completes);
        Assert.Equal("HTTP 503", Db.Text("SELECT last_error FROM outbox"));
        Assert.Equal(1, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NULL"));

        Time.Seconds += 2;
        await worker.FlushOnceAsync(ct);
        Assert.Equal(2, uploadPosts);
        Assert.Equal(2, puts);
        Assert.Equal(1, completes);
        Assert.Null(Db.Text("SELECT last_error FROM outbox"));
        Assert.Equal(Time.Seconds, Db.Number("SELECT uploaded_at FROM photos"));
        Assert.Equal(0, Db.PendingUploads);
    }

    [Theory]
    [InlineData(HttpStatusCode.BadRequest)]
    [InlineData(HttpStatusCode.Conflict)]
    [InlineData(HttpStatusCode.RequestEntityTooLarge)]
    public async Task PermanentUploadConflictsStopRetrying(HttpStatusCode status)
    {
        string session = StartSession();
        var photo = AddPhoto(session, "hash1", "derived/session/a.jpg", [1, 2, 3], 1);
        Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: false);
        var handler = new FakeHttpHandler(request =>
        {
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/galleries")
                return CloudHttp.Json($$"""
                    {"gallery_id":"gal_1","token":"{{GalleryToken}}","url":"{{GalleryUrl}}","expires_at":"2027-02-09T08:00:00Z"}
                    """);
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/uploads")
                return CloudHttp.Json("""{"error":"conflict"}""", status);
            throw new InvalidOperationException("unexpected " + request.Method + " " + request.Uri.AbsolutePath);
        });
        var logs = new List<string>();
        var worker = Worker(handler, logs.Add);
        var ct = TestContext.Current.CancellationToken;

        await worker.FlushOnceAsync(ct);
        Assert.Equal(1, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NOT NULL"));
        Assert.Equal(1, Db.Number("SELECT attempts FROM outbox"));
        Assert.Equal($"failed: HTTP {(int)status}", Db.Text("SELECT last_error FROM outbox"));
        Assert.Null(Db.Text("SELECT uploaded_at FROM photos"));
        Assert.Equal(0, Db.PendingUploads);
        Assert.Equal(2, handler.Requests.Count);
        Assert.Contains("outbox upload failed permanently", string.Join("\n", logs));

        await worker.FlushOnceAsync(ct);
        Assert.Equal(2, handler.Requests.Count);
    }

    [Fact]
    public async Task MissingFileAndInvalidPayloadAreTerminalWithoutBlockingPurge()
    {
        string session = StartSession();
        Assert.NotNull(Db.EnqueueUpload(session, "p1", "photo", "derived/session/missing.jpg", "image/jpeg", "hash"));
        Db.Execute("""
            INSERT INTO outbox(id,kind,payload,created_at,attempts,next_at)
            VALUES('bad1','upload','{"session_id":"s","photo_id":"p","kind":"photo","path":"../escape.jpg","content_type":"image/jpeg"}',1,0,1)
            """);
        Db.Execute("""
            INSERT INTO outbox(id,kind,payload,created_at,attempts,next_at)
            VALUES('bad2','upload','not json',1,0,1)
            """);
        var handler = new FakeHttpHandler(_ => throw new InvalidOperationException("no network expected"));
        var logs = new List<string>();
        var worker = Worker(handler, logs.Add);
        var ct = TestContext.Current.CancellationToken;
        await worker.FlushOnceAsync(ct);
        Assert.Empty(handler.Requests);
        Assert.Equal("missing file", Db.Text("SELECT last_error FROM outbox WHERE json_extract(payload,'$.path')='derived/session/missing.jpg'"));
        Assert.Equal(1, Db.Number("SELECT attempts FROM outbox WHERE json_extract(payload,'$.path')='derived/session/missing.jpg'"));
        Assert.Equal("failed: invalid payload", Db.Text("SELECT last_error FROM outbox WHERE id='bad1'"));
        Assert.Equal("failed: invalid payload", Db.Text("SELECT last_error FROM outbox WHERE id='bad2'"));
        Assert.Equal(3, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NOT NULL"));
        Assert.Equal(0, Db.PendingUploads);
        Assert.Contains("missing file", string.Join("\n", logs));
    }

    [Fact]
    public async Task EventsBatchByCountAndTreatAcceptedAndDuplicatesAsSent()
    {
        string session = StartSession();
        for (int i = 0; i < 105; i++)
        {
            Db.EnqueueEvent("print.done", session, new Dictionary<string, object>
            {
                ["layout"] = "4r",
                ["copies"] = 1
            });
        }
        var counts = new List<int>();
        var sizes = new List<int>();
        var handler = new FakeHttpHandler(request =>
        {
            Assert.Equal(HttpMethod.Post, request.Method);
            Assert.Equal("/v1/booth/events", request.Uri.AbsolutePath);
            var body = JsonNode.Parse(request.Text)!;
            var events = body["events"]!.AsArray();
            counts.Add(events.Count);
            sizes.Add(request.Body.Length);
            var ids = events.Select(item => item!["id"]!.GetValue<string>()).ToList();
            var accepted = ids.Where((_, index) => index % 2 == 0).ToArray();
            var duplicates = ids.Where((_, index) => index % 2 == 1).ToArray();
            return CloudHttp.Json(JsonSerializer.Serialize(new
            {
                accepted,
                duplicates,
                server_time = "2027-01-10T08:00:00Z"
            }));
        });
        var logs = new List<string>();
        var worker = Worker(handler, logs.Add);
        var ct = TestContext.Current.CancellationToken;
        await worker.FlushOnceAsync(ct);
        Assert.Equal(new[] { 100, 5 }, counts);
        Assert.All(sizes, size => Assert.True(size <= OutboxWorker.MaxEventBatchBytes));
        Assert.Equal(2, handler.Requests.Count);
        Assert.Equal(0, Db.PendingOutbox);
        Assert.Equal(105, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NOT NULL"));
        Assert.Equal(0, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NULL"));
        var first = handler.Requests[0];
        Assert.Equal($"Bearer {Token}", first.Header("Authorization"));
        Assert.Equal("app", first.Header("Bykami-Booth-Component"));
        Assert.StartsWith("events-", first.Header("Idempotency-Key"));
        var firstEvent = JsonNode.Parse(first.Text)!["events"]![0]!.AsObject();
        Assert.Equal("print.done", firstEvent["kind"]!.GetValue<string>());
        Assert.Equal(session, firstEvent["session_id"]!.GetValue<string>());
        Assert.Equal("4r", firstEvent["data"]!["layout"]!.GetValue<string>());
        Assert.Equal(1, firstEvent["data"]!["copies"]!.GetValue<int>());
        Assert.False(firstEvent.ContainsKey("phone"));
        Assert.Contains("outbox events sent", string.Join("\n", logs));
    }

    [Fact]
    public async Task EventsBatchByByteLimitAndOversizedSingleEventFailsTerminally()
    {
        string session = StartSession();
        for (int i = 0; i < 30; i++)
        {
            Db.EnqueueEvent("error", session, new Dictionary<string, object>
            {
                ["code"] = new string((char)('a' + i % 26), 12000)
            });
        }
        Db.EnqueueEvent("error", session, new Dictionary<string, object>
        {
            ["code"] = new string('z', 300 * 1024)
        });
        var sizes = new List<int>();
        var handler = new FakeHttpHandler(request =>
        {
            sizes.Add(request.Body.Length);
            var events = JsonNode.Parse(request.Text)!["events"]!.AsArray();
            var ids = events.Select(item => item!["id"]!.GetValue<string>()).ToArray();
            return CloudHttp.Json(JsonSerializer.Serialize(new
            {
                accepted = ids,
                duplicates = Array.Empty<string>()
            }));
        });
        var worker = Worker(handler);
        await worker.FlushOnceAsync(TestContext.Current.CancellationToken);
        Assert.True(handler.Requests.Count > 1);
        Assert.All(sizes, size => Assert.True(size <= OutboxWorker.MaxEventBatchBytes, $"batch was {size} bytes"));
        Assert.All(handler.Requests, request =>
            Assert.True(JsonNode.Parse(request.Text)!["events"]!.AsArray().Count <= OutboxWorker.MaxEventBatch));
        Assert.Equal(1, Db.Number("SELECT count(*) FROM outbox WHERE last_error='failed: event too large' AND sent_at IS NOT NULL"));
        Assert.Equal(0, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NULL"));
        Assert.Equal(31, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NOT NULL"));
    }

    [Fact]
    public async Task EventFailureBacksOffAndRetries()
    {
        string session = StartSession();
        Db.EnqueueEvent("print.done", session, new Dictionary<string, object> { ["layout"] = "4r", ["copies"] = 1 });
        Db.EnqueueEvent("print.failed", session, new Dictionary<string, object> { ["layout"] = "4r", ["copies"] = 2, ["reason"] = "spooler" });
        int posts = 0;
        var handler = new FakeHttpHandler(request =>
        {
            posts++;
            if (posts == 1)
                return CloudHttp.Json("""{"error":"busy"}""", HttpStatusCode.ServiceUnavailable);
            var events = JsonNode.Parse(request.Text)!["events"]!.AsArray();
            var ids = events.Select(item => item!["id"]!.GetValue<string>()).ToArray();
            return CloudHttp.Json(JsonSerializer.Serialize(new
            {
                accepted = ids,
                duplicates = Array.Empty<string>()
            }));
        });
        var worker = Worker(handler);
        var ct = TestContext.Current.CancellationToken;
        await worker.FlushOnceAsync(ct);
        Assert.Equal(1, posts);
        Assert.Equal(2, Db.PendingOutbox);
        Assert.Equal(1, Db.Number("SELECT attempts FROM outbox WHERE kind='event' LIMIT 1"));
        Assert.Equal("HTTP 503", Db.Text("SELECT last_error FROM outbox WHERE kind='event' LIMIT 1"));
        long nextAt = Db.Number("SELECT next_at FROM outbox WHERE kind='event' LIMIT 1");
        Assert.InRange(nextAt, Time.Seconds, Time.Seconds + 1);

        Time.Seconds += 2;
        await worker.FlushOnceAsync(ct);
        Assert.Equal(2, posts);
        Assert.Equal(0, Db.PendingOutbox);
        Assert.Equal(2, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NOT NULL AND attempts=1"));
    }

    [Fact]
    public async Task PurgeStaysBlockedWhilePendingThenProceedsAfterUploadSent()
    {
        string session = StartSession();
        var photo = AddPhoto(session, "hash1", "derived/session/a.jpg", [1, 2, 3, 4], Time.Seconds);
        Directory.CreateDirectory(PathOf("sessions"));
        File.WriteAllBytes(PathOf("sessions/hash1.jpg"), [5, 5, 5]);
        byte[] gif = [0x47, 0x49, 0x46];
        Directory.CreateDirectory(PathOf("clips/c1"));
        File.WriteAllBytes(PathOf("clips/c1/frame.jpg"), [6, 6]);
        File.WriteAllBytes(PathOf("clips/c1/movie.gif"), gif);
        Db.Execute("""
            INSERT INTO clips(id,photo_id,session_id,dir,frames,captured_at,gif_path,gif_at)
            VALUES('clip1',$0,$1,'clips/c1',1,$2,'clips/c1/movie.gif',$2)
            """, photo.PhotoId, session, Time.Seconds);
        foreach (string file in new[]
        {
            "sessions/hash1.jpg", "derived/session/a.jpg", "clips/c1/frame.jpg", "clips/c1/movie.gif"
        })
            File.SetLastWriteTimeUtc(PathOf(file), Time.GetUtcNow().UtcDateTime);
        Assert.Equal(2, Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: true));
        Assert.Equal(2, Db.PendingUploads);

        Time.Seconds += 8 * 86400;
        Db.Purge(Root);
        Assert.False(File.Exists(PathOf("sessions/hash1.jpg")));
        Assert.Equal(Time.Seconds, Db.Number("SELECT purged_at FROM photos"));
        Assert.True(File.Exists(photo.Full));
        Assert.True(File.Exists(PathOf("clips/c1/movie.gif")));
        Assert.Equal(1, Db.Number("SELECT count(*) FROM clips WHERE purged_at IS NULL"));

        var cloud = new SuccessCloud();
        var worker = Worker(cloud.Handler);
        await worker.FlushOnceAsync(TestContext.Current.CancellationToken);
        Assert.Equal(0, Db.PendingUploads);
        Assert.Equal(Time.Seconds, Db.Number("SELECT uploaded_at FROM photos"));
        Assert.Equal(2, cloud.Uploads);

        Db.Purge(Root);
        Assert.False(File.Exists(photo.Full));
        Assert.False(File.Exists(PathOf("clips/c1/movie.gif")));
        Assert.Equal(Time.Seconds, Db.Number("SELECT purged_at FROM clips"));
        Assert.False(Directory.Exists(PathOf("clips/c1")));
    }

    [Fact]
    public async Task LogsAndOutboxNeverExposeSecretsOrSignedUrls()
    {
        string session = StartSession();
        var photo = AddPhoto(session, "hash1", "derived/session/a.jpg", [1, 2, 3], 1);
        Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: false);
        const string signed = "https://r2.example.test/put/up_1?X-Amz-Signature=" + PutSecret;
        var handler = new FakeHttpHandler(request =>
        {
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/galleries")
                return CloudHttp.Json($$"""
                    {"gallery_id":"gal_1","token":"{{GalleryToken}}","url":"{{GalleryUrl}}","expires_at":"2027-02-09T08:00:00Z"}
                    """);
            if (request.Method == HttpMethod.Post && request.Uri.AbsolutePath == "/v1/booth/uploads")
                return CloudHttp.Json($$"""
                    {"upload_id":"up_1","put_url":"{{signed}}","expires_in":60}
                    """);
            if (request.Method == HttpMethod.Put)
                return CloudHttp.Json("{\"error\":\"storage said " + signed + "\"}", HttpStatusCode.ServiceUnavailable);
            throw new InvalidOperationException("unexpected request");
        });
        var logs = new List<string>();
        var worker = Worker(handler, logs.Add);
        await worker.FlushOnceAsync(TestContext.Current.CancellationToken);
        string allLogs = string.Join("\n", logs);
        foreach (string secret in new[] { Token, GalleryToken, GalleryUrl, PutSecret, signed, "r2.example.test" })
        {
            Assert.DoesNotContain(secret, allLogs);
            Assert.DoesNotContain(secret, Db.Text("SELECT last_error FROM outbox") ?? "");
            Assert.DoesNotContain(secret, Db.Text("SELECT payload FROM outbox") ?? "");
        }
        Assert.Equal("HTTP 503", Db.Text("SELECT last_error FROM outbox"));
        Assert.Equal(1, Db.Number("SELECT count(*) FROM outbox WHERE sent_at IS NULL"));
    }

    [Fact]
    public async Task DisabledWorkerDoesNotFlush()
    {
        string session = StartSession();
        var photo = AddPhoto(session, "hash1", "derived/session/a.jpg", [1, 2], 1);
        Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: false);
        var handler = new FakeHttpHandler(_ => throw new InvalidOperationException("no network expected"));
        var worker = Worker(handler, enabled: () => false);
        Assert.Equal(0, await worker.FlushOnceAsync(TestContext.Current.CancellationToken));
        Assert.Empty(handler.Requests);
        Assert.Equal(1, Db.PendingUploads);
    }

    [Fact]
    public void ClipsAreEnqueuedOnlyWhenEnabled()
    {
        string session = StartSession();
        var photo = AddPhoto(session, "hash1", "derived/session/a.jpg", [1, 2], 1);
        Directory.CreateDirectory(PathOf("clips/c1"));
        File.WriteAllBytes(PathOf("clips/c1/movie.gif"), [0x47, 0x49, 0x46]);
        Db.Execute("""
            INSERT INTO clips(id,photo_id,session_id,dir,frames,captured_at,gif_path,gif_at)
            VALUES('clip1',$0,$1,'clips/c1',1,$2,'clips/c1/movie.gif',$2)
            """, photo.PhotoId, session, Time.Seconds);
        Assert.Equal(1, Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: false));
        Assert.Equal(0, Db.Number("SELECT count(*) FROM outbox WHERE json_extract(payload,'$.kind')='clip'"));
        Assert.Equal(1, Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: true));
        Assert.Equal(1, Db.Number("SELECT count(*) FROM outbox WHERE json_extract(payload,'$.kind')='clip'"));
        Assert.Equal(0, Db.EnqueueDeliveryUploads(session, Root, [photo.Full], includeClips: true));
    }

    [Fact]
    public void RetryDelayIsFullJitterWithCap()
    {
        var worker = Worker(new FakeHttpHandler(_ => throw new InvalidOperationException()), random: new Random(7));
        for (int attempts = 1; attempts <= 15; attempts++)
        {
            long max = Math.Min(OutboxWorker.RetryCapSeconds,
                (long)OutboxWorker.RetryBaseSeconds << Math.Min(attempts - 1, 20));
            for (int i = 0; i < 20; i++)
                Assert.InRange(worker.RetryDelaySeconds(attempts), 0, (int)max);
        }
        Assert.InRange(worker.RetryDelaySeconds(100), 0, OutboxWorker.RetryCapSeconds);
    }
}
