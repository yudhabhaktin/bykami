using System.Globalization;
using System.Security.Cryptography;
using System.Text.Json;

namespace Bykami.Booth.Core;

public enum Step { Attract, Pay, Session, Frame, Capture, Review, Delivery, Done, Closed, Maintenance, Operator }

public sealed class Kiosk
{
    public const int HoldMs = 1400, FlashMs = 320, PollMs = 2000;
    public Step Screen { get; private set; }
    public long Idle { get; private set; }
    public long Remaining { get; private set; }
    public long Countdown { get; private set; }
    public bool Running { get; private set; }
    public static int Target(int takes, int need, int limit) => Math.Min(takes >= need ? takes + need : need, limit);
    public void Touch() => Idle = 0;
    public void Navigate(Step step, int minutes = 5)
    {
        Screen = step;
        Stop();
        Touch();
        if (step == Step.Session) Remaining = minutes * 60000L;
    }
    public void Restore(long remaining) => Remaining = remaining;
    public void Count(bool first)
    {
        Running = true;
        Countdown = first ? 5000 : 3000;
    }
    public void Stop()
    {
        Running = false;
        Countdown = 0;
    }
    public bool Tick(long milliseconds, bool healthy)
    {
        Idle += milliseconds;
        if (Screen == Step.Capture && healthy || Screen == Step.Review)
        {
            Remaining = Math.Max(0, Remaining - milliseconds);
            Countdown = Math.Max(0, Countdown - milliseconds);
        }
        return Screen == Step.Pay && Idle >= 45000 || Screen == Step.Done && Idle >= 12000;
    }
}

public enum Access { None, Staff, Technician }
public record PinHash(byte[] Salt, byte[] Digest)
{
    public const int DefaultIterations = 600000;
    public const int MinCloudIterations = 600000;
    public const int MaxCloudIterations = 9999999;

    public int Iterations { get; init; } = DefaultIterations;

    static byte[] Derive(string pin, byte[] salt, int iterations, int length) =>
        Rfc2898DeriveBytes.Pbkdf2(pin, salt, iterations, HashAlgorithmName.SHA256, length);

    public static PinHash Create(string pin)
    {
        if (pin.Length is < 6 or > 12 || !pin.All(char.IsAsciiDigit)) throw new ArgumentException();
        var salt = RandomNumberGenerator.GetBytes(16);
        return new(salt, Derive(pin, salt, DefaultIterations, 32)) { Iterations = DefaultIterations };
    }

    /// <summary>
    /// Parses the cloud PIN hash format
    /// <c>pbkdf2-sha256$iterations$salt_base64$hash_base64</c> with 600000–9999999
    /// iterations. Invalid input returns false without throwing.
    /// </summary>
    public static bool TryParse(string? encoded, out PinHash? hash)
    {
        hash = null;
        if (string.IsNullOrEmpty(encoded)) return false;
        string[] parts = encoded.Split('$');
        if (parts.Length != 4 || parts[0] != "pbkdf2-sha256") return false;
        string iterationText = parts[1];
        if (iterationText.Length is < 6 or > 7 || iterationText[0] == '0' ||
            !iterationText.All(char.IsAsciiDigit))
            return false;
        if (!int.TryParse(iterationText, NumberStyles.None, CultureInfo.InvariantCulture, out int iterations) ||
            iterations < MinCloudIterations || iterations > MaxCloudIterations)
            return false;
        if (!TryDecodeBase64(parts[2], 16, out var salt) || !TryDecodeBase64(parts[3], 32, out var digest))
            return false;
        hash = new PinHash(salt, digest) { Iterations = iterations };
        return true;
    }

    public bool Matches(string pin)
    {
        if (Salt is null || Digest is null || Salt.Length == 0 || Digest.Length == 0 || Iterations <= 0)
            return false;
        return CryptographicOperations.FixedTimeEquals(Digest, Derive(pin, Salt, Iterations, Digest.Length));
    }

    static bool TryDecodeBase64(string text, int minLength, out byte[] bytes)
    {
        bytes = [];
        if (text.Length < minLength) return false;
        foreach (char c in text)
            if (!(char.IsAsciiLetterOrDigit(c) || c is '+' or '/' or '='))
                return false;
        var buffer = new byte[text.Length];
        if (!Convert.TryFromBase64String(text, buffer, out int written) || written == 0) return false;
        bytes = buffer[..written];
        return true;
    }
}

// An enrolled host can supply either or both hashes from its verified config
// snapshot. A null hash disables that cloud role.
public record RolePins(PinHash? Technician, PinHash? Staff);

public sealed class DeviceSettings
{
    public RolePins? Local { get; set; }
    public int Failures { get; set; }
    public DateTimeOffset LockedUntil { get; set; }
    public string Camera { get; set; } = "sim-camera";
    public string Printer { get; set; } = "sim-printer";
    [System.Text.Json.Serialization.JsonPropertyName("queue")]
    public string Queue { get; set; } = "DS-RX1";
    [System.Text.Json.Serialization.JsonPropertyName("cut_queue")]
    public string CutQueue { get; set; } = "DS-RX1 cut";
    [System.Text.Json.Serialization.JsonPropertyName("strip_mode")]
    public string StripMode { get; set; } = "App4x6TwoUp";
    public string? WebcamDevice { get; set; }
    public string? WebcamNameHint { get; set; }
    public string? DigiCamControlUrl { get; set; }
    public string? DigiCamControlModel { get; set; }
    public string HotFolder { get; set; } = "hot";
    public string DataRoot { get; set; } = ".";
    [System.Text.Json.Serialization.JsonPropertyName("api_base_url")]
    public string ApiBaseUrl { get; set; } = Cloud.BoothApiOptions.DefaultBaseUrl;
    public string LogLevel { get; set; } = "Info";
    public int Rotation { get; set; }
    public int Scale { get; set; } = 100;
    public bool Stall { get; set; }
    public bool Closed { get; set; }
    public bool Maintenance { get; set; }

    public static DeviceSettings Load(string root)
    {
        var path = Path.Combine(root, "device.json");
        return File.Exists(path) ? JsonSerializer.Deserialize<DeviceSettings>(File.ReadAllBytes(path))
            ?? throw new InvalidDataException() : new();
    }

    public void Save(string root)
    {
        Directory.CreateDirectory(root);
        var path = Path.Combine(root, "device.json");
        File.WriteAllBytes(path + ".tmp", JsonSerializer.SerializeToUtf8Bytes(this));
        File.Move(path + ".tmp", path, true);
    }

    public Access Login(string root, string pin, DateTimeOffset now, RolePins? cloud = null)
    {
        if (now < LockedUntil || (cloud ?? Local) is not RolePins pins) return Access.None;
        bool tech = pins.Technician?.Matches(pin) == true;
        bool staff = pins.Staff?.Matches(pin) == true;
        if (tech || staff) Failures = 0;
        else if (++Failures >= 5)
        {
            LockedUntil = now.AddMinutes(5);
            Failures = 0;
        }
        Save(root);
        return tech ? Access.Technician : staff ? Access.Staff : Access.None;
    }
}

public sealed partial class Store
{
    public void SaveCamera(string id, string template, bool cut, long remainingMs)
    {
        Atomic(() =>
        {
            Execute("UPDATE sessions SET template_id=$1 WHERE id=$0 AND state='open'", id, template);
            Execute("""
                INSERT INTO sessions_ui(session_id,photo_deadline_at,cut) VALUES($0,$1,$2)
                ON CONFLICT(session_id) DO UPDATE SET photo_deadline_at=excluded.photo_deadline_at,cut=excluded.cut
                """, id, clock.GetUtcNow().ToUnixTimeMilliseconds() + remainingMs, cut);
        });
    }

    public (string Frame, bool Cut, long Remaining)? CameraState(string id)
    {
        var rows = Query("""
            SELECT template_id,cut,photo_deadline_at FROM sessions JOIN sessions_ui ON id=session_id
            WHERE id=$0 AND photo_deadline_at IS NOT NULL
            """, r => (r.GetString(0), r.GetBoolean(1),
                Math.Max(0, r.GetInt64(2) - clock.GetUtcNow().ToUnixTimeMilliseconds())), id);
        return rows.Count == 0 ? null : rows[0];
    }

    public string? LiveSimulation => Text("""
        SELECT id FROM sessions WHERE state IN ('awaiting_payment','open') AND outlet_id='sim'
        AND EXISTS(SELECT 1 FROM payments WHERE session_id=sessions.id AND provider='sim')
        """);
}
