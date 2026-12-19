using System.Globalization;
using System.IO.Compression;
using System.Text;
using System.Text.Json;
using System.Text.RegularExpressions;
using Bykami.Booth.Core.Cloud;

namespace Bykami.Booth.Core;

public sealed record DiagnosticsLog(string Name, string Text);

public sealed record DiagnosticsInput(
    DateTimeOffset GeneratedAt,
    string AppVersion,
    string OsBuild,
    string Runtime,
    string TimeZone,
    bool SupervisorConnected,
    bool Enrolled,
    string? BoothId,
    string? OutletCode,
    string? ApiBaseUrl,
    int AppliedVersion,
    int? PendingVersion,
    string DoctorText,
    DeviceSettings Settings,
    BoothConfig? Config,
    IReadOnlyDictionary<string, long> DbCounts,
    string? InventoryJson,
    IReadOnlyList<DiagnosticsLog> Logs,
    string? Token);

/// <summary>
/// Builds the sanitized diagnostics ZIP. It never includes photos, phone
/// numbers, tokens, PIN material or API keys; known secret values are redacted
/// from every entry in addition to excluding them by construction.
/// </summary>
public static class DiagnosticsBundle
{
    public const int MaxBytes = 10 << 20;
    public const int MaxLogChars = 128 * 1024;
    public const int MaxDoctorChars = 64 * 1024;

    private static readonly Regex BearerPattern = new(
        @"\bBearer\s+[A-Za-z0-9._~+/=-]+", RegexOptions.IgnoreCase | RegexOptions.CultureInvariant | RegexOptions.Compiled);
    private static readonly Regex PinHashPattern = new(
        @"pbkdf2-sha256\$[^\s""']+", RegexOptions.IgnoreCase | RegexOptions.CultureInvariant | RegexOptions.Compiled);
    private static readonly Regex PhonePattern = new(
        @"(?<!\d)(?:\+?62[ -]?|0)8[0-9](?:[ -]?[0-9]){6,11}(?!\d)", RegexOptions.CultureInvariant | RegexOptions.Compiled);
    private static readonly Regex KeyValueSecretPattern = new(
        @"\b(api[_-]?key|token|secret|password|pin|put_url|gallery_token|gallery_url|signed_url)\s*[:=]\s*[^\s,;]+",
        RegexOptions.IgnoreCase | RegexOptions.CultureInvariant | RegexOptions.Compiled);
    private static readonly Regex GalleryUrlPattern = new(
        @"\bhttps?://[^\s""'<>]+/g/[^\s""'<>]+",
        RegexOptions.IgnoreCase | RegexOptions.CultureInvariant | RegexOptions.Compiled);
    private static readonly Regex SignedUrlPattern = new(
        @"\bhttps?://[^\s""'<>]+[?&](?:X-Amz-[A-Za-z0-9-]+|X-Goog-[A-Za-z0-9-]+|Signature|sig|token)=[^\s""'<>]*",
        RegexOptions.IgnoreCase | RegexOptions.CultureInvariant | RegexOptions.Compiled);

    public static byte[] Build(DiagnosticsInput input)
    {
        ArgumentNullException.ThrowIfNull(input);
        ArgumentNullException.ThrowIfNull(input.Settings);
        IReadOnlyList<string> secrets = CollectSecrets(input);

        var entries = new List<(string Name, string Content)>
        {
            ("diagnostics.json", Redact(ManifestJson(input), secrets)),
            ("doctor.txt", Redact(Tail(input.DoctorText, MaxDoctorChars), secrets)),
            ("device.json", Redact(DeviceSettingsJson(input.Settings), secrets)),
            ("config-summary.json", Redact(ConfigSummaryJson(input.Config, input.AppliedVersion, input.PendingVersion), secrets))
        };
        var usedNames = new HashSet<string>(StringComparer.OrdinalIgnoreCase) { "diagnostics.json", "doctor.txt", "device.json", "config-summary.json" };
        int index = 0;
        foreach (var log in input.Logs ?? [])
        {
            index++;
            if (log is null) continue;
            string fileName = SafeName(log.Name, index);
            string name = "logs/" + fileName;
            int suffix = 1;
            while (!usedNames.Add(name))
            {
                name = $"logs/{Path.GetFileNameWithoutExtension(fileName)}-{suffix++}{Path.GetExtension(fileName)}";
            }
            entries.Add((name, Redact(Tail(log.Text, MaxLogChars), secrets)));
        }

        using var buffer = new MemoryStream();
        using (var zip = new ZipArchive(buffer, ZipArchiveMode.Create, leaveOpen: true))
        {
            foreach (var (name, content) in entries)
            {
                var entry = zip.CreateEntry(name, CompressionLevel.Optimal);
                using var stream = entry.Open();
                byte[] bytes = Encoding.UTF8.GetBytes(content ?? "");
                stream.Write(bytes, 0, bytes.Length);
            }
        }
        if (buffer.Length > MaxBytes)
            throw new InvalidDataException("Diagnostics bundle melebihi 10 MiB.");
        return buffer.ToArray();
    }

    public static string DeviceSettingsJson(DeviceSettings settings)
    {
        ArgumentNullException.ThrowIfNull(settings);
        var document = new Dictionary<string, object?>
        {
            ["camera"] = settings.Camera,
            ["printer"] = settings.Printer,
            ["queue"] = settings.Queue,
            ["cut_queue"] = settings.CutQueue,
            ["strip_mode"] = settings.StripMode,
            ["hot_folder"] = settings.HotFolder,
            ["data_root"] = settings.DataRoot,
            ["api_base_url"] = settings.ApiBaseUrl,
            ["log_level"] = settings.LogLevel,
            ["rotation"] = settings.Rotation,
            ["scale"] = settings.Scale,
            ["stall"] = settings.Stall,
            ["closed"] = settings.Closed,
            ["maintenance"] = settings.Maintenance,
            ["local_staff_pin_configured"] = settings.Local?.Staff is not null,
            ["local_technician_pin_configured"] = settings.Local?.Technician is not null
        };
        return JsonSerializer.Serialize(document);
    }

    public static string ConfigSummaryJson(BoothConfig? config, int appliedVersion, int? pendingVersion)
    {
        var summary = new Dictionary<string, object?>
        {
            ["configured"] = config is not null,
            ["applied_version"] = appliedVersion,
            ["pending_version"] = pendingVersion
        };
        if (config is null) return JsonSerializer.Serialize(summary);
        summary["version"] = config.Version;
        summary["outlet"] = config.Outlet is { } outlet
            ? new Dictionary<string, object?>
            {
                ["id"] = outlet.Id,
                ["code"] = outlet.Code,
                ["name"] = outlet.Name,
                ["timezone"] = outlet.Timezone,
                ["active"] = outlet.Active
            }
            : null;
        summary["placement"] = config.Placement;
        summary["opening_hours"] = config.OpeningHours is { } hours
            ? new Dictionary<string, object?>
            {
                ["open"] = hours.Open.ToString("HH:mm", CultureInfo.InvariantCulture),
                ["close"] = hours.Close.ToString("HH:mm", CultureInfo.InvariantCulture)
            }
            : null;
        summary["closed_dates"] = config.ClosedDates.Select(date => date.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture)).ToArray();
        summary["open_override"] = config.OpenOverride.ToString().ToLowerInvariant();
        summary["update_window"] = config.UpdateWindow is { } window
            ? new Dictionary<string, object?>
            {
                ["start"] = window.Start.ToString("HH:mm", CultureInfo.InvariantCulture),
                ["end"] = window.End.ToString("HH:mm", CultureInfo.InvariantCulture)
            }
            : null;
        summary["features"] = new Dictionary<string, object?>
        {
            ["digital_delivery"] = config.Features.DigitalDelivery,
            ["clips"] = config.Features.Clips,
            ["payment_mode"] = config.Features.PaymentMode
        };
        summary["texts"] = config.Texts;
        summary["desired_drivers"] = config.DesiredDrivers;
        summary["consent_version"] = config.ConsentVersion;
        summary["heartbeat_interval_s"] = config.HeartbeatIntervalS;
        summary["retention_days"] = config.RetentionDays;
        summary["staff_pin_configured"] = !string.IsNullOrWhiteSpace(config.StaffPinHash);
        summary["technician_pin_configured"] = !string.IsNullOrWhiteSpace(config.TechnicianPinHash);
        summary["catalog"] = new Dictionary<string, object?>
        {
            ["packages"] = (config.Catalog?.Packages ?? []).Select(package => new Dictionary<string, object?>
            {
                ["id"] = package.Id,
                ["name"] = package.Name,
                ["price_idr"] = package.PriceIdr,
                ["duration_minutes"] = package.DurationMinutes,
                ["take_limit"] = package.TakeLimit,
                ["template_id"] = package.TemplateId,
                ["print_copies"] = package.PrintCopies
            }).ToArray()
        };
        return JsonSerializer.Serialize(summary);
    }

    public static string Redact(string? text, IEnumerable<string> secrets)
    {
        if (string.IsNullOrEmpty(text)) return "";
        string result = text;
        foreach (string secret in secrets ?? [])
        {
            if (string.IsNullOrEmpty(secret) || secret.Length < 4) continue;
            result = result.Replace(secret, "[REDACTED]", StringComparison.Ordinal);
        }
        result = BearerPattern.Replace(result, "Bearer [REDACTED]");
        result = PinHashPattern.Replace(result, "[REDACTED]");
        result = GalleryUrlPattern.Replace(result, "[REDACTED_GALLERY]");
        result = SignedUrlPattern.Replace(result, "[REDACTED_URL]");
        result = KeyValueSecretPattern.Replace(result, match => match.Groups[1].Value + "=[REDACTED]");
        result = PhonePattern.Replace(result, "[REDACTED_PHONE]");
        return result;
    }

    public static string Tail(string? text, int maxChars)
    {
        if (string.IsNullOrEmpty(text)) return "";
        if (maxChars <= 0) return "";
        return text.Length <= maxChars ? text : text[^maxChars..];
    }

    private static IReadOnlyList<string> CollectSecrets(DiagnosticsInput input)
    {
        var secrets = new List<string>();
        if (!string.IsNullOrWhiteSpace(input.Token)) secrets.Add(input.Token);
        if (input.Config is { } config)
        {
            if (!string.IsNullOrWhiteSpace(config.StaffPinHash)) secrets.Add(config.StaffPinHash);
            if (!string.IsNullOrWhiteSpace(config.TechnicianPinHash)) secrets.Add(config.TechnicianPinHash);
        }
        if (input.Settings.Local is { } pins)
        {
            foreach (var hash in new[] { pins.Technician, pins.Staff })
            {
                if (hash is null) continue;
                secrets.Add(Convert.ToBase64String(hash.Salt));
                secrets.Add(Convert.ToBase64String(hash.Digest));
            }
        }
        return secrets;
    }

    private static string ManifestJson(DiagnosticsInput input)
    {
        JsonElement? inventory = null;
        if (!string.IsNullOrWhiteSpace(input.InventoryJson))
        {
            try
            {
                using var parsed = JsonDocument.Parse(input.InventoryJson);
                if (parsed.RootElement.ValueKind is JsonValueKind.Array or JsonValueKind.Object)
                    inventory = parsed.RootElement.Clone();
            }
            catch (JsonException)
            {
                inventory = null;
            }
        }
        var manifest = new Dictionary<string, object?>
        {
            ["generated_at"] = input.GeneratedAt.ToUniversalTime()
                .ToString("yyyy-MM-dd'T'HH:mm:ss.fff'Z'", CultureInfo.InvariantCulture),
            ["versions"] = new Dictionary<string, object?>
            {
                ["app"] = input.AppVersion,
                ["runtime"] = input.Runtime,
                ["os_build"] = input.OsBuild
            },
            ["timezone"] = input.TimeZone,
            ["supervisor_connected"] = input.SupervisorConnected,
            ["enrolled"] = input.Enrolled,
            ["booth_id"] = input.BoothId,
            ["outlet_code"] = input.OutletCode,
            ["api_base_url"] = input.ApiBaseUrl,
            ["config"] = new Dictionary<string, object?>
            {
                ["applied_version"] = input.AppliedVersion,
                ["pending_version"] = input.PendingVersion
            },
            ["db"] = input.DbCounts,
            ["inventory"] = inventory
        };
        return JsonSerializer.Serialize(manifest);
    }

    private static string SafeName(string? name, int fallbackIndex)
    {
        string fileName = string.IsNullOrWhiteSpace(name) ? $"log-{fallbackIndex}.txt" : Path.GetFileName(name);
        var builder = new StringBuilder(fileName.Length);
        foreach (char c in fileName)
            builder.Append(char.IsAsciiLetterOrDigit(c) || c is '.' or '-' or '_' ? c : '_');
        string result = builder.ToString().Trim('.');
        return string.IsNullOrWhiteSpace(result) ? $"log-{fallbackIndex}.txt" : result;
    }
}
