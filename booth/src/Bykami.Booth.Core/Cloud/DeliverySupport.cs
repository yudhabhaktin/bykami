using System.Net;

namespace Bykami.Booth.Core.Cloud;

/// <summary>
/// Consent wording is owned by the API contract. A resolved config snapshot
/// carries the configured version; the parser's placeholder default ("1") and
/// an absent snapshot both fall back to the launch wording version.
/// </summary>
public static class DeliveryConsent
{
    public const string DefaultVersion = "kiosk-consent-2026-07";

    public static string Resolve(BoothConfig? config)
    {
        string? version = config?.ConsentVersion;
        if (string.IsNullOrWhiteSpace(version) || string.Equals(version, "1", StringComparison.Ordinal))
            return DefaultVersion;
        return version;
    }
}

public sealed record DeliverySubmitResult(bool Ok, string Message);

/// <summary>
/// Indonesian customer-facing copy for the WhatsApp delivery request. The
/// phone number and server response bodies never become part of these strings.
/// </summary>
public static class DeliveryMessages
{
    public const string Success = "Link dikirim lewat WhatsApp.";
    public const string Inactive = "Pengiriman WhatsApp belum aktif.";
    public const string InvalidPhone = "Nomor WhatsApp tidak valid.";
    public const string ExpiredGallery = "Galeri sudah kedaluwarsa. Coba scan QR lagi.";
    public const string Offline = "Tidak ada koneksi. Coba lagi.";
    public const string Timeout = "Koneksi ke server habis waktu. Coba lagi.";
    public const string Generic = "Gagal mengirim ke WhatsApp. Coba lagi.";

    public static string Describe(Exception error)
    {
        ArgumentNullException.ThrowIfNull(error);
        return error switch
        {
            BoothApiException { StatusCode: HttpStatusCode.ServiceUnavailable } => Inactive,
            BoothApiException { StatusCode: HttpStatusCode.BadRequest } => InvalidPhone,
            BoothApiException { StatusCode: HttpStatusCode.Gone } => ExpiredGallery,
            BoothApiException => Generic,
            BoothApiTransportException { TimedOut: true } => Timeout,
            BoothApiTransportException => Offline,
            IOException => Offline,
            BoothApiProtocolException => Generic,
            InvalidOperationException => Generic,
            _ => Generic
        };
    }
}
