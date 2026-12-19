using System.Net;
using Bykami.Booth.Core.Cloud;

public class DeliveryTests
{
    [Fact]
    public void ConsentVersionUsesAppliedValueOrDefault()
    {
        Assert.Equal("kiosk-consent-2026-07", DeliveryConsent.DefaultVersion);
        Assert.Equal("kiosk-consent-2026-07", BoothApiClient.DefaultConsentVersion);
        Assert.Equal("kiosk-consent-2026-07", DeliveryConsent.Resolve(null));
        Assert.Equal("kiosk-consent-2026-07", DeliveryConsent.Resolve(BoothConfig.Parse("{}")));
        Assert.Equal("kiosk-consent-2026-07", DeliveryConsent.Resolve(BoothConfig.Parse("""{"consent_version":"1"}""")));
        Assert.Equal("kiosk-consent-2027-01",
            DeliveryConsent.Resolve(BoothConfig.Parse("""{"consent_version":"kiosk-consent-2027-01"}""")));
    }

    [Fact]
    public void DeliveryErrorsMapToClearIndonesianCopyWithoutPhoneOrServerText()
    {
        Assert.Equal("Pengiriman WhatsApp belum aktif.",
            DeliveryMessages.Describe(new BoothApiException(HttpStatusCode.ServiceUnavailable, "service unavailable")));
        Assert.Equal("Nomor WhatsApp tidak valid.",
            DeliveryMessages.Describe(new BoothApiException(HttpStatusCode.BadRequest, "invalid booth payload")));
        Assert.Equal("Galeri sudah kedaluwarsa. Coba scan QR lagi.",
            DeliveryMessages.Describe(new BoothApiException(HttpStatusCode.Gone, "gallery expired")));
        Assert.Equal(DeliveryMessages.Offline, DeliveryMessages.Describe(new BoothApiTransportException("failed", false)));
        Assert.Equal(DeliveryMessages.Timeout, DeliveryMessages.Describe(new BoothApiTransportException("timed out", true)));
        Assert.Equal(DeliveryMessages.Generic, DeliveryMessages.Describe(new BoothApiProtocolException("bad")));
        Assert.Equal("Link dikirim lewat WhatsApp.", DeliveryMessages.Success);
        string description = DeliveryMessages.Describe(new BoothApiException(HttpStatusCode.BadRequest, "081234567890"));
        Assert.DoesNotContain("081234567890", description);
    }

    [Fact]
    public async Task RequestDeliveryCanSupplyExplicitConsentVersion()
    {
        const string phone = "081234567890";
        var handler = new FakeHttpHandler(_ => CloudHttp.Json("""
            {"delivery_id":"del_1","gallery_id":"gal_1","state":"queued"}
            """));
        var client = new BoothApiClient(new HttpClient(handler), new BoothApiOptions
        {
            Version = "1.4.27",
            Component = BoothComponent.App,
            TokenProvider = () => "tok_secret"
        });
        var ct = TestContext.Current.CancellationToken;
        var result = await client.RequestDeliveryAsync("sess_1", phone, null, ct);
        Assert.Equal("del_1", result.DeliveryId);
        var body = System.Text.Json.Nodes.JsonNode.Parse(handler.Requests[0].Text)!;
        Assert.Equal("kiosk-consent-2026-07", body["consent_version"]!.GetValue<string>());
        Assert.Equal(phone, body["phone"]!.GetValue<string>());

        await client.RequestDeliveryAsync("sess_1", phone, "kiosk-consent-2027-01", ct);
        body = System.Text.Json.Nodes.JsonNode.Parse(handler.Requests[1].Text)!;
        Assert.Equal("kiosk-consent-2027-01", body["consent_version"]!.GetValue<string>());
    }
}
