using System.Net;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Cloud;

public class MediaApiClientTests
{
    private static BoothApiClient Client(FakeHttpHandler handler, string? token = "tok_secret")
        => new(new HttpClient(handler), new BoothApiOptions
        {
            Version = "1.4.27",
            Component = BoothComponent.App,
            TokenProvider = token is null ? null : () => token
        });

    private static void AssertBoothHeaders(CapturedRequest request, string token = "tok_secret")
    {
        Assert.Equal("1.4.27", request.Header("Bykami-Booth-Version"));
        Assert.Equal("app", request.Header("Bykami-Booth-Component"));
        Assert.Equal("bykami-booth/1.4.27", request.Header("User-Agent"));
        Assert.Equal($"Bearer {token}", request.Header("Authorization"));
    }

    [Fact]
    public async Task GalleryPostsSessionIdAndParsesCapabilityWithRedactedToString()
    {
        const string token = "gal_token_secret";
        const string url = "https://gallery.bykami.id/g/" + token;
        const string json = $$"""
            {"gallery_id":"gal_1","token":"{{token}}","url":"{{url}}","expires_at":"2027-02-09T08:00:00Z"}
            """;
        var handler = new FakeHttpHandler(_ => CloudHttp.Json(json));
        var ct = TestContext.Current.CancellationToken;
        var result = await Client(handler).CreateGalleryAsync("session1", ct);
        var request = Assert.Single(handler.Requests);
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/galleries", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request);
        Assert.StartsWith("application/json", request.Header("Content-Type"));
        Assert.StartsWith("gallery-", request.Header("Idempotency-Key"));
        Assert.Equal("""{"session_id":"session1"}""", request.Text);
        Assert.Equal("gal_1", result.GalleryId);
        Assert.Equal(token, result.Token);
        Assert.Equal(url, result.Url);
        Assert.Equal(new DateTimeOffset(2027, 2, 9, 8, 0, 0, TimeSpan.Zero), result.ExpiresAt);
        Assert.DoesNotContain(token, result.ToString());
        Assert.DoesNotContain(url, result.ToString());

        await Assert.ThrowsAsync<ArgumentException>(() => Client(handler).CreateGalleryAsync(".session", ct));
        Assert.Single(handler.Requests);
    }

    [Fact]
    public async Task GalleryRejectsMalformedResponsesWithoutEchoingSecrets()
    {
        var ct = TestContext.Current.CancellationToken;
        foreach (string body in new[]
        {
            """{"gallery_id":"g","token":"","url":"https://gallery.bykami.id/g/secret_token","expires_at":"2027-02-09T08:00:00Z"}""",
            """{"gallery_id":"g","token":"secret_token","url":"relative/g/secret_token","expires_at":"2027-02-09T08:00:00Z"}""",
            """{"gallery_id":"g","token":"secret_token","url":"https://gallery.bykami.id/g/secret_token"}"""
        })
        {
            var handler = new FakeHttpHandler(_ => CloudHttp.Json(body));
            var error = await Assert.ThrowsAsync<BoothApiProtocolException>(
                () => Client(handler).CreateGalleryAsync("session1", ct));
            Assert.DoesNotContain("secret_token", error.Message);
        }
    }

    [Fact]
    public async Task UploadPostsExactBodyAndParsesPresignedTarget()
    {
        string digest = new('a', 64);
        const string putUrl = "https://r2.example.test/booth/b/s/" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + ".jpg?X-Amz-Signature=put_sig_secret";
        const string json = $$"""
            {"upload_id":"up_1","put_url":"{{putUrl}}","expires_in":60}
            """;
        var handler = new FakeHttpHandler(_ => CloudHttp.Json(json));
        var ct = TestContext.Current.CancellationToken;
        var result = await Client(handler).CreateUploadAsync("s1", "p1", "photo", digest.ToUpperInvariant(), 123456, "image/jpeg", ct);
        var request = Assert.Single(handler.Requests);
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/uploads", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request);
        Assert.StartsWith("upload-", request.Header("Idempotency-Key"));
        var body = JsonNode.Parse(request.Text)!.AsObject();
        Assert.Equal(6, body.Count);
        Assert.Equal("s1", body["session_id"]!.GetValue<string>());
        Assert.Equal("p1", body["photo_id"]!.GetValue<string>());
        Assert.Equal("photo", body["kind"]!.GetValue<string>());
        Assert.Equal(digest, body["sha256"]!.GetValue<string>());
        Assert.Equal(123456, body["bytes"]!.GetValue<long>());
        Assert.Equal("image/jpeg", body["content_type"]!.GetValue<string>());
        Assert.False(body.ContainsKey("gallery_token"));
        Assert.Equal("up_1", result.UploadId);
        Assert.Equal(putUrl, result.PutUrl);
        Assert.Equal(60, result.ExpiresIn);
        Assert.DoesNotContain("put_sig_secret", result.ToString());
        Assert.DoesNotContain("r2.example.test", result.ToString());
    }

    [Fact]
    public async Task UploadValidatesArgumentsAndResponse()
    {
        string digest = new('a', 64);
        var handler = new FakeHttpHandler(_ => CloudHttp.Json("{}"));
        var client = Client(handler);
        var ct = TestContext.Current.CancellationToken;
        await Assert.ThrowsAsync<ArgumentException>(() => client.CreateUploadAsync("s1", "p1", "photo", "abc", 1, "image/jpeg", ct));
        await Assert.ThrowsAsync<ArgumentException>(() => client.CreateUploadAsync("s1", "p1", "video", digest, 1, "image/jpeg", ct));
        await Assert.ThrowsAsync<ArgumentException>(() => client.CreateUploadAsync("s1", "p1", "photo", digest, 1, "image/gif", ct));
        await Assert.ThrowsAsync<ArgumentException>(() => client.CreateUploadAsync("s1", "p1", "clip", digest, 1, "image/jpeg", ct));
        await Assert.ThrowsAsync<ArgumentOutOfRangeException>(() => client.CreateUploadAsync("s1", "p1", "photo", digest, 0, "image/jpeg", ct));
        await Assert.ThrowsAsync<ArgumentOutOfRangeException>(() => client.CreateUploadAsync("s1", "p1", "photo", digest, BoothApiClient.MaxUploadBytes + 1, "image/jpeg", ct));
        await Assert.ThrowsAsync<ArgumentException>(() => client.CreateUploadAsync(".s1", "p1", "photo", digest, 1, "image/jpeg", ct));
        Assert.Empty(handler.Requests);

        foreach (string body in new[]
        {
            """{"upload_id":"u","expires_in":60}""",
            """{"upload_id":"","put_url":"https://r2.example.test/secret_url","expires_in":60}""",
            """{"upload_id":"u","put_url":"not-a-url/secret_url","expires_in":60}""",
            """{"upload_id":"u","put_url":"https://r2.example.test/secret_url","expires_in":0}""",
            """{"upload_id":"u","put_url":"https://r2.example.test/secret_url","expires_in":301}"""
        })
        {
            var malformed = new FakeHttpHandler(_ => CloudHttp.Json(body));
            var error = await Assert.ThrowsAsync<BoothApiProtocolException>(
                () => Client(malformed).CreateUploadAsync("s1", "p1", "clip", digest, 3, "image/gif", ct));
            Assert.DoesNotContain("secret_url", error.Message);
        }
    }

    [Fact]
    public async Task CompletePostsToUploadPathAndRequiresCompleteState()
    {
        var handler = new FakeHttpHandler(_ => CloudHttp.Json("""{"upload_id":"up_1","state":"complete"}"""));
        var ct = TestContext.Current.CancellationToken;
        var result = await Client(handler).CompleteUploadAsync("up_1", ct);
        var request = Assert.Single(handler.Requests);
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/uploads/up_1/complete", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request);
        Assert.Empty(request.Body);
        Assert.False(request.HasHeader("Idempotency-Key"));
        Assert.Equal("up_1", result.UploadId);
        Assert.Equal("complete", result.State);

        var pending = new FakeHttpHandler(_ => CloudHttp.Json("""{"upload_id":"up_1","state":"pending"}"""));
        await Assert.ThrowsAsync<BoothApiProtocolException>(
            () => Client(pending).CompleteUploadAsync("up_1", ct));
    }

    [Fact]
    public async Task DeliveryPostsDefaultConsentAndPassesPhoneWithoutLeakingIt()
    {
        const string phone = "081234567890";
        var responses = new Queue<HttpResponseMessage>([
            CloudHttp.Json("""{"delivery_id":"del_1","gallery_id":"gal_1","state":"queued"}"""),
            CloudHttp.Json("""{"delivery_id":"del_1","gallery_id":"gal_1","state":"queued"}"""),
            CloudHttp.Json("""{"error":"invalid booth payload"}""", HttpStatusCode.BadRequest),
            CloudHttp.Json("""{"error":"service unavailable"}""", HttpStatusCode.ServiceUnavailable)
        ]);
        var handler = new FakeHttpHandler(_ => responses.Dequeue());
        var client = Client(handler);
        var ct = TestContext.Current.CancellationToken;
        var result = await client.RequestDeliveryAsync("session1", phone, ct);
        var request = handler.Requests[0];
        Assert.Equal(HttpMethod.Post, request.Method);
        Assert.Equal("https://app.bykami.id/v1/booth/deliveries", request.Uri.AbsoluteUri);
        AssertBoothHeaders(request);
        Assert.StartsWith("delivery-", request.Header("Idempotency-Key"));
        Assert.DoesNotContain(phone, request.Header("Idempotency-Key"));
        var body = JsonNode.Parse(request.Text)!.AsObject();
        Assert.Equal(3, body.Count);
        Assert.Equal("session1", body["session_id"]!.GetValue<string>());
        Assert.Equal(phone, body["phone"]!.GetValue<string>());
        Assert.Equal("kiosk-consent-2026-07", body["consent_version"]!.GetValue<string>());
        Assert.Equal("del_1", result.DeliveryId);
        Assert.Equal("gal_1", result.GalleryId);
        Assert.Equal("queued", result.State);

        var explicitVersion = await client.RequestDeliveryAsync("session1", phone, "kiosk-consent-2026-07", ct);
        Assert.Equal(JsonNode.Parse(handler.Requests[0].Text)!.ToJsonString(), JsonNode.Parse(handler.Requests[1].Text)!.ToJsonString());

        var bad = await Assert.ThrowsAsync<BoothApiException>(
            () => client.RequestDeliveryAsync("session1", phone, "kiosk-consent-2026-07", ct));
        Assert.Equal(HttpStatusCode.BadRequest, bad.StatusCode);
        Assert.DoesNotContain(phone, bad.Message);
        Assert.Equal("Nomor WhatsApp tidak valid.", DeliveryMessages.Describe(bad));

        var unavailable = await Assert.ThrowsAsync<BoothApiException>(
            () => client.RequestDeliveryAsync("session1", phone, "kiosk-consent-2026-07", ct));
        Assert.Equal(HttpStatusCode.ServiceUnavailable, unavailable.StatusCode);
        Assert.DoesNotContain(phone, unavailable.Message);
        Assert.Equal("Pengiriman WhatsApp belum aktif.", DeliveryMessages.Describe(unavailable));

        await Assert.ThrowsAsync<ArgumentException>(() => client.RequestDeliveryAsync("session1", " ", ct));
        Assert.Equal(4, handler.Requests.Count);
    }

    [Fact]
    public async Task DeliveryProtocolRejectsMissingFields()
    {
        var handler = new FakeHttpHandler(_ => CloudHttp.Json("""{"delivery_id":"del_1","state":"queued"}"""));
        await Assert.ThrowsAsync<BoothApiProtocolException>(
            () => Client(handler).RequestDeliveryAsync("session1", "081234567890", TestContext.Current.CancellationToken));
    }

    [Fact]
    public async Task SignedPutSendsRawBytesWithoutBoothAuthOrHeaders()
    {
        const string signed = "https://r2.example.test/booth/b/s/abc.jpg?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=url_secret_sig";
        byte[] bytes = [0x01, 0x02, 0x03, 0xfe, 0xff];
        var handler = new FakeHttpHandler(_ => CloudHttp.Empty(HttpStatusCode.OK));
        var ct = TestContext.Current.CancellationToken;
        await Client(handler).UploadToSignedUrlAsync(signed, bytes, "image/jpeg", ct);
        var request = Assert.Single(handler.Requests);
        Assert.Equal(HttpMethod.Put, request.Method);
        Assert.Equal(signed, request.Uri.AbsoluteUri);
        Assert.False(request.HasHeader("Authorization"));
        Assert.False(request.HasHeader("Bykami-Booth-Version"));
        Assert.False(request.HasHeader("Bykami-Booth-Component"));
        Assert.False(request.HasHeader("Idempotency-Key"));
        Assert.Equal("image/jpeg", request.Header("Content-Type"));
        Assert.Equal(bytes.Length.ToString(), request.Header("Content-Length"));
        Assert.Equal(bytes, request.Body);
    }

    [Fact]
    public async Task SignedPutErrorsNeverIncludeTheSignedUrl()
    {
        const string signed = "https://r2.example.test/booth/b/s/abc.jpg?X-Amz-Signature=url_secret_sig";
        byte[] bytes = [1, 2, 3];
        var ct = TestContext.Current.CancellationToken;

        foreach (HttpStatusCode status in new[] { HttpStatusCode.Forbidden, HttpStatusCode.Conflict, HttpStatusCode.ServiceUnavailable })
        {
            var rejected = new FakeHttpHandler(_ => CloudHttp.Json("""{"error":"https://r2.example.test/secret"}""", status));
            var error = await Assert.ThrowsAsync<BoothApiException>(
                () => Client(rejected).UploadToSignedUrlAsync(signed, bytes, "image/png", ct));
            Assert.Equal(status, error.StatusCode);
            Assert.DoesNotContain("r2.example.test", error.Message);
            Assert.DoesNotContain("url_secret_sig", error.Message);
            Assert.DoesNotContain("secret", error.Message);
        }

        var transport = new FakeHttpHandler(_ => throw new HttpRequestException("failed " + signed));
        var network = await Assert.ThrowsAsync<BoothApiTransportException>(
            () => Client(transport).UploadToSignedUrlAsync(signed, bytes, "image/png", ct));
        Assert.Null(network.InnerException);
        Assert.DoesNotContain("r2.example.test", network.Message);
        Assert.DoesNotContain("url_secret_sig", network.Message);

        var client = Client(transport);
        await Assert.ThrowsAsync<ArgumentException>(() => client.UploadToSignedUrlAsync("/relative?secret", bytes, "image/png", ct));
        await Assert.ThrowsAsync<ArgumentOutOfRangeException>(() => client.UploadToSignedUrlAsync(signed, [], "image/png", ct));
        await Assert.ThrowsAsync<ArgumentOutOfRangeException>(() => client.UploadToSignedUrlAsync(signed, new byte[BoothApiClient.MaxUploadBytes + 1], "image/png", ct));
    }
}
