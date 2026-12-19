using System.IO.Compression;
using System.Text;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Xunit;

public class DiagnosticsTests
{
    private const string Token = "tok_secret_value";
    private const string TechHash = "pbkdf2-sha256$600000$dGVjaHNhbHQxMjM0NTY=$dGVjaGRpZ2VzdGRpZ2VzdGRpZ2VzdGRpZ2VzdGRpZ2VzdA==";
    private const string StaffHash = "pbkdf2-sha256$600000$c3RhZnNhbHQxMjM0NTY=$c3RhZmRkaWdlc3RkaWdlc3RkaWdlc3RkaWdlc3RkaWdlc3Q=";
    private const string Phone = "0812-3456-7890";

    private static DiagnosticsInput Input(IReadOnlyList<DiagnosticsLog>? logs = null)
    {
        var localTech = new PinHash(
            Enumerable.Range(1, 16).Select(i => (byte)i).ToArray(),
            Enumerable.Range(1, 32).Select(i => (byte)i).ToArray()) { Iterations = 600000 };
        var localStaff = new PinHash(
            Enumerable.Range(17, 16).Select(i => (byte)i).ToArray(),
            Enumerable.Range(33, 32).Select(i => (byte)i).ToArray()) { Iterations = 600000 };
        var config = BoothConfig.Parse($$"""
            {
              "version": 43,
              "outlet": {"id":"out_1","code":"jajag","name":"Jajag #1","timezone":"Asia/Jakarta","active":true},
              "placement": "lantai 1",
              "opening_hours": {"open":"10:00","close":"22:00"},
              "closed_dates": ["2027-01-10"],
              "open_override": "auto",
              "update_window": {"start":"22:30","end":"09:30"},
              "features": {"digital_delivery":false,"clips":true,"payment_mode":"cashier"},
              "texts": {"welcome":"Halo"},
              "desired_drivers": {"camera":"canon-edsdk","printer":"spooler"},
              "consent_version": "1",
              "heartbeat_interval_s": 30,
              "retention_days": 7,
              "catalog": {"packages":[{"id":"standard","name":"Standar","price_idr":45000,"duration_minutes":5,"take_limit":15,"template_id":"gacoan-1-taplak","print_copies":1}]},
              "staff_pin_hash": "{{StaffHash}}",
              "technician_pin_hash": "{{TechHash}}"
            }
            """);
        var settings = new DeviceSettings
        {
            Camera = "canon-edsdk",
            Printer = "spooler",
            Queue = "DS-RX1",
            CutQueue = "DS-RX1 cut",
            ApiBaseUrl = "https://app.bykami.id",
            Local = new RolePins(localTech, localStaff)
        };
        var logText =
            $"token={Token} pin={TechHash} local tech={Convert.ToBase64String(localTech.Salt)}/{Convert.ToBase64String(localTech.Digest)} " +
            $"phone={Phone} Authorization: Bearer abc.def.ghi";
        return new DiagnosticsInput(
            new DateTimeOffset(2027, 1, 10, 8, 0, 0, TimeSpan.Zero),
            "1.4.27",
            "10.0.26100",
            ".NET 10",
            "Asia/Jakarta",
            true,
            true,
            "bth_01",
            "jajag",
            "https://app.bykami.id",
            43,
            null,
            "Kamera ok · " + logText,
            settings,
            config,
            new Dictionary<string, long> { ["sessions"] = 3, ["photos"] = 9 },
            """[{"role":"printer","driver":"spooler","model":"DS-RX1"}]""",
            logs ?? [new DiagnosticsLog("app.log", logText), new DiagnosticsLog("supervisor.log", "ok")],
            Token);
    }

    private static Dictionary<string, string> ReadZip(byte[] bytes)
    {
        var entries = new Dictionary<string, string>(StringComparer.Ordinal);
        using var stream = new MemoryStream(bytes);
        using var zip = new ZipArchive(stream, ZipArchiveMode.Read);
        foreach (var entry in zip.Entries)
        {
            using var reader = new StreamReader(entry.Open(), Encoding.UTF8);
            entries[entry.FullName] = reader.ReadToEnd();
        }
        return entries;
    }

    [Fact]
    public void BundleContainsRequiredEntriesAndStripsSecrets()
    {
        var bundle = DiagnosticsBundle.Build(Input());
        Assert.InRange(bundle.Length, 1, DiagnosticsBundle.MaxBytes);
        var entries = ReadZip(bundle);
        Assert.Contains("diagnostics.json", entries.Keys);
        Assert.Contains("doctor.txt", entries.Keys);
        Assert.Contains("device.json", entries.Keys);
        Assert.Contains("config-summary.json", entries.Keys);
        Assert.Contains("logs/app.log", entries.Keys);
        Assert.Contains("logs/supervisor.log", entries.Keys);

        string localeTech = Convert.ToBase64String(Enumerable.Range(1, 16).Select(i => (byte)i).ToArray());
        string localeDigest = Convert.ToBase64String(Enumerable.Range(1, 32).Select(i => (byte)i).ToArray());
        string all = string.Join("\n", entries.Values);
        Assert.DoesNotContain(Token, all);
        Assert.DoesNotContain(TechHash, all);
        Assert.DoesNotContain(StaffHash, all);
        Assert.DoesNotContain(localeTech, all);
        Assert.DoesNotContain(localeDigest, all);
        Assert.DoesNotContain(Phone, all);
        Assert.DoesNotContain("abc.def.ghi", all);
        Assert.DoesNotContain("pbkdf2-sha256$", all);
        Assert.Contains("[REDACTED]", all);

        string device = entries["device.json"];
        Assert.Contains("\"camera\":\"canon-edsdk\"", device);
        Assert.Contains("\"local_staff_pin_configured\":true", device);
        Assert.DoesNotContain("\"Local\"", device);
        Assert.DoesNotContain("\"Salt\"", device);

        string config = entries["config-summary.json"];
        Assert.Contains("\"applied_version\":43", config);
        Assert.Contains("\"staff_pin_configured\":true", config);
        Assert.Contains("\"technician_pin_configured\":true", config);
        Assert.Contains("\"price_idr\":45000", config);
        Assert.Contains("\"outlet\":", config);
        Assert.DoesNotContain("staff_pin_hash", config);
        Assert.DoesNotContain("technician_pin_hash", config);

        string manifest = entries["diagnostics.json"];
        Assert.Contains("\"app\":\"1.4.27\"", manifest);
        Assert.Contains("\"os_build\":\"10.0.26100\"", manifest);
        Assert.Contains("\"sessions\":3", manifest);
        Assert.Contains("\"booth_id\":\"bth_01\"", manifest);
        Assert.Contains("\"generated_at\":\"2027-01-10T08:00:00.000Z\"", manifest);
        Assert.Contains("\"role\":\"printer\"", manifest);
    }

    [Fact]
    public void EmptyConfigAndSettingsStillBuildAndPhoneVariantsAreMasked()
    {
        var minimal = new DiagnosticsInput(
            DateTimeOffset.UnixEpoch,
            "1.0.0",
            "os",
            "runtime",
            "UTC",
            false,
            false,
            null,
            null,
            null,
            0,
            null,
            "",
            new DeviceSettings(),
            null,
            new Dictionary<string, long>(),
            null,
            [new DiagnosticsLog("../evil.log", "hubungi 081234567890 atau +62 812 3456 7891")],
            null);
        var entries = ReadZip(DiagnosticsBundle.Build(minimal));
        Assert.Contains("logs/evil.log", entries.Keys);
        string log = entries["logs/evil.log"];
        Assert.DoesNotContain("081234567890", log);
        Assert.DoesNotContain("812 3456 7891", log);
        Assert.Contains("[REDACTED_PHONE]", log);
        Assert.Contains("\"configured\":false", entries["config-summary.json"]);
        Assert.Contains("\"inventory\":null", entries["diagnostics.json"]);
    }

    [Fact]
    public void RedactsGalleryTokensAndPresignedUrls()
    {
        const string text =
            "gallery https://gallery.bykami.id/g/gal_secret_token " +
            "put https://r2.example.test/booth/x?X-Amz-Signature=put_secret_sig&X-Amz-Expires=60 " +
            "put_url=https://r2.example.test/put?token=abc gallery_token=gal_secret_token";
        string redacted = DiagnosticsBundle.Redact(text, []);
        Assert.DoesNotContain("gal_secret_token", redacted);
        Assert.DoesNotContain("put_secret_sig", redacted);
        Assert.DoesNotContain("r2.example.test/put?token=abc", redacted);
        Assert.Contains("[REDACTED_GALLERY]", redacted);
        Assert.Contains("[REDACTED_URL]", redacted);
        Assert.Contains("put_url=[REDACTED]", redacted);
        Assert.Contains("gallery_token=[REDACTED]", redacted);
    }

    [Fact]
    public void LongLogsAreTailedAndBundleStaysWithinLimit()
    {
        string head = "HEAD-MARKER-" + new string('a', 200 * 1024);
        string tail = new string('b', 200 * 1024) + "TAIL-MARKER";
        var logs = new List<DiagnosticsLog> { new("app.log", head + tail) };
        var bytes = DiagnosticsBundle.Build(Input(logs));
        Assert.True(bytes.Length <= DiagnosticsBundle.MaxBytes);
        var entries = ReadZip(bytes);
        Assert.DoesNotContain("HEAD-MARKER", entries["logs/app.log"]);
        Assert.Contains("TAIL-MARKER", entries["logs/app.log"]);
        Assert.Equal("TAIL-MARKER", DiagnosticsBundle.Tail("HEAD" + "TAIL-MARKER", 11));
        Assert.Equal(11, DiagnosticsBundle.Tail(new string('x', 100), 11).Length);
        Assert.Equal("", DiagnosticsBundle.Tail(null, 10));
    }
}

public class CacheTests
{
    [Fact]
    public void ClearRemovesOnlySyncedFramesCache()
    {
        string root = Directory.CreateTempSubdirectory().FullName;
        try
        {
            Directory.CreateDirectory(Path.Combine(root, "frames", "gacoan-1"));
            Directory.CreateDirectory(Path.Combine(root, "sessions"));
            Directory.CreateDirectory(Path.Combine(root, "derived"));
            Directory.CreateDirectory(Path.Combine(root, "sheets"));
            Directory.CreateDirectory(Path.Combine(root, "clips"));
            File.WriteAllText(Path.Combine(root, "frames", "gacoan-1", "frame.png"), "cached");
            File.WriteAllText(Path.Combine(root, "frames", "stray.txt"), "cached");
            File.WriteAllText(Path.Combine(root, "sessions", "photo.jpg"), "photo");
            File.WriteAllText(Path.Combine(root, "derived", "d.jpg"), "derived");
            File.WriteAllText(Path.Combine(root, "sheets", "s.jpg"), "sheet");
            File.WriteAllText(Path.Combine(root, "clips", "c.gif"), "clip");
            File.WriteAllText(Path.Combine(root, "operator.log"), "log");
            File.WriteAllText(Path.Combine(root, "device.json"), "{}");

            Assert.Equal(2, SyncedFramesCache.Clear(root));
            Assert.True(Directory.Exists(Path.Combine(root, "frames")));
            Assert.Empty(Directory.GetFileSystemEntries(Path.Combine(root, "frames")));
            Assert.True(File.Exists(Path.Combine(root, "sessions", "photo.jpg")));
            Assert.True(File.Exists(Path.Combine(root, "derived", "d.jpg")));
            Assert.True(File.Exists(Path.Combine(root, "sheets", "s.jpg")));
            Assert.True(File.Exists(Path.Combine(root, "clips", "c.gif")));
            Assert.True(File.Exists(Path.Combine(root, "operator.log")));
            Assert.True(File.Exists(Path.Combine(root, "device.json")));
            Assert.Equal(0, SyncedFramesCache.Clear(root));
            Assert.Equal(0, SyncedFramesCache.Clear(Path.Combine(root, "missing-root")));
        }
        finally
        {
            Directory.Delete(root, true);
        }
    }
}
