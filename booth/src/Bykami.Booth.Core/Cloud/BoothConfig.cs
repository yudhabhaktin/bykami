using System.Globalization;
using System.Text.Json;
using Bykami.Booth.Core.Devices;

namespace Bykami.Booth.Core.Cloud;

/// <summary>Raised when a resolved booth config document is not valid JSON or has an invalid shape.</summary>
public sealed class BoothConfigException : Exception
{
    public BoothConfigException(string message, Exception? inner = null) : base(message, inner)
    {
    }
}

public enum OpenOverride { Auto, Open, Closed }

public sealed record BoothConfigOutlet(
    string Id,
    string Code,
    string? Name,
    string? Address,
    string Timezone,
    double? Latitude,
    double? Longitude,
    bool Active);

public sealed record BoothCatalogPackage(
    string Id,
    string? Name,
    int? PriceIdr,
    int? DurationMinutes,
    int? TakeLimit,
    string? TemplateId,
    int? PrintCopies);

public sealed record BoothCatalog(IReadOnlyList<BoothCatalogPackage> Packages);

public sealed record OpeningHours(TimeOnly Open, TimeOnly Close);

/// <summary>
/// Update window in outlet-local time. Start is inclusive and end is exclusive;
/// a start after end crosses midnight. Equal start and end is an empty window.
/// </summary>
public sealed record UpdateWindow(TimeOnly Start, TimeOnly End)
{
    public bool Contains(TimeOnly nowLocal) =>
        Start <= End ? nowLocal >= Start && nowLocal < End : nowLocal >= Start || nowLocal < End;
}

public sealed record BoothFeatures(bool DigitalDelivery, bool Clips, string PaymentMode)
{
    public static BoothFeatures Default { get; } = new(false, true, "cashier");
}

/// <summary>
/// The package the booth sells for this config. <see cref="CloudPackageId"/> is null
/// when the built-in package is used unchanged.
/// </summary>
public sealed record ResolvedOffer(Package Package, string? CloudPackageId)
{
    public bool FromCloud => CloudPackageId is not null;

    public static ResolvedOffer Resolve(BoothCatalog? catalog, Package builtin)
    {
        ArgumentNullException.ThrowIfNull(builtin);
        BoothCatalogPackage? selected = null;
        if (catalog?.Packages is { Count: > 0 } packages)
        {
            foreach (var candidate in packages)
            {
                if (candidate is not null && string.Equals(candidate.Id, builtin.Id, StringComparison.Ordinal))
                {
                    selected = candidate;
                    break;
                }
            }
            selected ??= packages[0];
        }
        if (selected is null) return new ResolvedOffer(builtin, null);
        var package = new Package(
            selected.Id,
            !string.IsNullOrWhiteSpace(selected.Name) ? selected.Name : builtin.Name,
            selected.PriceIdr ?? builtin.PriceIdr,
            selected.DurationMinutes is > 0 ? selected.DurationMinutes.Value : builtin.DurationMinutes,
            selected.TakeLimit is > 0 ? selected.TakeLimit.Value : builtin.TakeLimit,
            !string.IsNullOrWhiteSpace(selected.TemplateId) ? selected.TemplateId : builtin.TemplateId,
            selected.PrintCopies is > 0 ? selected.PrintCopies.Value : builtin.PrintCopies);
        return new ResolvedOffer(package, selected.Id);
    }
}

public sealed record BoothConfig(
    int Version,
    BoothConfigOutlet? Outlet,
    string Placement,
    BoothCatalog? Catalog,
    OpeningHours? OpeningHours,
    IReadOnlyList<DateOnly> ClosedDates,
    OpenOverride OpenOverride,
    UpdateWindow? UpdateWindow,
    BoothFeatures Features,
    IReadOnlyDictionary<string, string> Texts,
    IReadOnlyDictionary<string, string> DesiredDrivers,
    string ConsentVersion,
    int HeartbeatIntervalS,
    int RetentionDays,
    string StaffPinHash,
    string TechnicianPinHash)
{
    /// <summary>
    /// Parses a resolved API config document. Absent or empty sections take the
    /// documented defaults: version 0, no outlet/catalog/hours/window, auto override,
    /// empty lists/maps, features (digital_delivery false, clips true, payment_mode
    /// "cashier"), consent_version "1", heartbeat interval 30 s, retention 7 days
    /// and empty PIN hashes. Wrong JSON types and out-of-range values are rejected
    /// with <see cref="BoothConfigException"/>.
    /// </summary>
    public static BoothConfig Parse(string json)
    {
        if (string.IsNullOrWhiteSpace(json))
            throw new BoothConfigException("Booth config JSON is required.");
        JsonDocument document;
        try
        {
            document = JsonDocument.Parse(json, new JsonDocumentOptions { AllowDuplicateProperties = false });
        }
        catch (JsonException error)
        {
            throw new BoothConfigException("Invalid booth config JSON.", error);
        }
        using (document)
        {
            var root = document.RootElement;
            if (root.ValueKind != JsonValueKind.Object)
                throw new BoothConfigException("Booth config must be a JSON object.");
            try
            {
                return new BoothConfig(
                    Int(root, "version", 0, 0, int.MaxValue, "version"),
                    ParseOutlet(root),
                    String(root, "placement", "", "placement"),
                    ParseCatalog(root),
                    ParseOpeningHours(root),
                    ParseClosedDates(root),
                    ParseOpenOverride(root),
                    ParseUpdateWindow(root),
                    ParseFeatures(root),
                    StringMap(root, "texts", StringComparer.Ordinal),
                    StringMap(root, "desired_drivers", StringComparer.OrdinalIgnoreCase),
                    String(root, "consent_version", "1", "consent_version"),
                    Int(root, "heartbeat_interval_s", 30, 10, 60, "heartbeat_interval_s"),
                    Int(root, "retention_days", 7, 1, 365, "retention_days"),
                    String(root, "staff_pin_hash", "", "staff_pin_hash"),
                    String(root, "technician_pin_hash", "", "technician_pin_hash"));
            }
            catch (BoothConfigException)
            {
                throw;
            }
            catch (Exception error) when (error is FormatException or OverflowException or InvalidOperationException)
            {
                throw new BoothConfigException("Invalid booth config document.", error);
            }
        }
    }

    public ResolvedOffer ResolveOffer(Package builtin) => ResolvedOffer.Resolve(Catalog, builtin);

    public ResolvedOffer ResolveOffer(Catalog builtin)
    {
        ArgumentNullException.ThrowIfNull(builtin);
        return ResolveOffer(builtin.Only);
    }

    public string? DesiredDriver(DeviceRole role)
    {
        string key = DriverPrecedence.RoleKey(role);
        return DesiredDrivers.TryGetValue(key, out var driver) && !string.IsNullOrWhiteSpace(driver)
            ? driver
            : null;
    }

    public bool IsInUpdateWindow(TimeOnly nowLocal) => UpdateWindow?.Contains(nowLocal) ?? false;

    private static JsonElement? Field(JsonElement obj, string name)
    {
        if (!obj.TryGetProperty(name, out var value) || value.ValueKind == JsonValueKind.Null) return null;
        return value;
    }

    private static string String(JsonElement obj, string name, string defaultValue, string label)
    {
        if (Field(obj, name) is not { } value) return defaultValue;
        if (value.ValueKind != JsonValueKind.String)
            throw new BoothConfigException($"{label} must be a string.");
        return value.GetString() ?? defaultValue;
    }

    private static string? OptionalString(JsonElement obj, string name, string label)
    {
        if (Field(obj, name) is not { } value) return null;
        if (value.ValueKind != JsonValueKind.String)
            throw new BoothConfigException($"{label} must be a string.");
        return value.GetString();
    }

    private static int Int(JsonElement obj, string name, int defaultValue, int min, int max, string label)
    {
        if (Field(obj, name) is not { } value) return defaultValue;
        if (value.ValueKind != JsonValueKind.Number || !value.TryGetInt32(out int number) ||
            number < min || number > max)
            throw new BoothConfigException($"{label} must be an integer between {min} and {max}.");
        return number;
    }

    private static int? OptionalInt(JsonElement obj, string name, int min, int max, string label)
    {
        if (Field(obj, name) is not { } value) return null;
        if (value.ValueKind != JsonValueKind.Number || !value.TryGetInt32(out int number) ||
            number < min || number > max)
            throw new BoothConfigException($"{label} must be an integer between {min} and {max}.");
        return number;
    }

    private static bool Bool(JsonElement obj, string name, bool defaultValue, string label)
    {
        if (Field(obj, name) is not { } value) return defaultValue;
        if (value.ValueKind is not (JsonValueKind.True or JsonValueKind.False))
            throw new BoothConfigException($"{label} must be a boolean.");
        return value.GetBoolean();
    }

    private static double? OptionalDouble(JsonElement obj, string name, string label)
    {
        if (Field(obj, name) is not { } value) return null;
        if (value.ValueKind != JsonValueKind.Number || !value.TryGetDouble(out double number) ||
            !double.IsFinite(number))
            throw new BoothConfigException($"{label} must be a number.");
        return number;
    }

    private static TimeOnly Time(JsonElement obj, string name, string label)
    {
        if (Field(obj, name) is not { } value || value.ValueKind != JsonValueKind.String)
            throw new BoothConfigException($"{label} must be HH:mm.");
        string? text = value.GetString();
        if (text is null || text.Length != 5 ||
            !TimeOnly.TryParseExact(text, "HH:mm", CultureInfo.InvariantCulture, DateTimeStyles.None, out var time))
            throw new BoothConfigException($"{label} must be HH:mm.");
        return time;
    }

    private static BoothConfigOutlet? ParseOutlet(JsonElement root)
    {
        if (Field(root, "outlet") is not { } element) return null;
        if (element.ValueKind != JsonValueKind.Object)
            throw new BoothConfigException("outlet must be an object.");
        return new BoothConfigOutlet(
            String(element, "id", "", "outlet.id"),
            String(element, "code", "", "outlet.code"),
            OptionalString(element, "name", "outlet.name"),
            OptionalString(element, "address", "outlet.address"),
            String(element, "timezone", "", "outlet.timezone"),
            OptionalDouble(element, "latitude", "outlet.latitude"),
            OptionalDouble(element, "longitude", "outlet.longitude"),
            Bool(element, "active", true, "outlet.active"));
    }

    private static BoothCatalog? ParseCatalog(JsonElement root)
    {
        if (Field(root, "catalog") is not { } catalog) return null;
        if (catalog.ValueKind != JsonValueKind.Object)
            throw new BoothConfigException("catalog must be an object.");
        if (!catalog.TryGetProperty("packages", out var packages) ||
            packages.ValueKind == JsonValueKind.Null)
            return new BoothCatalog([]);
        if (packages.ValueKind != JsonValueKind.Array)
            throw new BoothConfigException("catalog.packages must be an array.");
        var list = new List<BoothCatalogPackage>();
        var seen = new HashSet<string>(StringComparer.Ordinal);
        foreach (var item in packages.EnumerateArray())
        {
            if (item.ValueKind != JsonValueKind.Object)
                throw new BoothConfigException("catalog.packages entries must be objects.");
            string id = String(item, "id", "", "catalog.packages.id");
            if (string.IsNullOrWhiteSpace(id))
                throw new BoothConfigException("catalog.packages.id is required.");
            if (!seen.Add(id))
                throw new BoothConfigException($"Duplicate catalog package id '{id}'.");
            list.Add(new BoothCatalogPackage(
                id,
                OptionalString(item, "name", "catalog.packages.name"),
                OptionalInt(item, "price_idr", 0, 100_000_000, "catalog.packages.price_idr"),
                OptionalInt(item, "duration_minutes", 0, int.MaxValue, "catalog.packages.duration_minutes"),
                OptionalInt(item, "take_limit", 0, int.MaxValue, "catalog.packages.take_limit"),
                OptionalString(item, "template_id", "catalog.packages.template_id"),
                OptionalInt(item, "print_copies", 0, int.MaxValue, "catalog.packages.print_copies")));
        }
        return new BoothCatalog(list);
    }

    private static OpeningHours? ParseOpeningHours(JsonElement root)
    {
        if (Field(root, "opening_hours") is not { } element) return null;
        if (element.ValueKind != JsonValueKind.Object)
            throw new BoothConfigException("opening_hours must be an object.");
        if (!element.TryGetProperty("open", out _) && !element.TryGetProperty("close", out _)) return null;
        return new OpeningHours(
            Time(element, "open", "opening_hours.open"),
            Time(element, "close", "opening_hours.close"));
    }

    private static IReadOnlyList<DateOnly> ParseClosedDates(JsonElement root)
    {
        if (Field(root, "closed_dates") is not { } element) return [];
        if (element.ValueKind != JsonValueKind.Array)
            throw new BoothConfigException("closed_dates must be an array.");
        var dates = new List<DateOnly>();
        foreach (var item in element.EnumerateArray())
        {
            if (item.ValueKind != JsonValueKind.String)
                throw new BoothConfigException("closed_dates entries must be yyyy-MM-dd strings.");
            string? text = item.GetString();
            if (text is null || text.Length != 10 ||
                !DateOnly.TryParseExact(text, "yyyy-MM-dd", CultureInfo.InvariantCulture, DateTimeStyles.None, out var date))
                throw new BoothConfigException("closed_dates entries must be yyyy-MM-dd strings.");
            dates.Add(date);
        }
        return dates;
    }

    private static OpenOverride ParseOpenOverride(JsonElement root)
    {
        if (Field(root, "open_override") is not { } element) return OpenOverride.Auto;
        if (element.ValueKind != JsonValueKind.String)
            throw new BoothConfigException("open_override must be a string.");
        return element.GetString() switch
        {
            "auto" => OpenOverride.Auto,
            "open" => OpenOverride.Open,
            "closed" => OpenOverride.Closed,
            _ => throw new BoothConfigException("open_override must be open, closed or auto.")
        };
    }

    private static UpdateWindow? ParseUpdateWindow(JsonElement root)
    {
        if (Field(root, "update_window") is not { } element) return null;
        if (element.ValueKind != JsonValueKind.Object)
            throw new BoothConfigException("update_window must be an object.");
        if (!element.TryGetProperty("start", out _) && !element.TryGetProperty("end", out _)) return null;
        return new UpdateWindow(
            Time(element, "start", "update_window.start"),
            Time(element, "end", "update_window.end"));
    }

    private static BoothFeatures ParseFeatures(JsonElement root)
    {
        var defaults = BoothFeatures.Default;
        if (Field(root, "features") is not { } element) return defaults;
        if (element.ValueKind != JsonValueKind.Object)
            throw new BoothConfigException("features must be an object.");
        string mode = String(element, "payment_mode", defaults.PaymentMode, "features.payment_mode");
        if (string.IsNullOrWhiteSpace(mode))
            throw new BoothConfigException("features.payment_mode must not be empty.");
        return new BoothFeatures(
            Bool(element, "digital_delivery", defaults.DigitalDelivery, "features.digital_delivery"),
            Bool(element, "clips", defaults.Clips, "features.clips"),
            mode);
    }

    private static IReadOnlyDictionary<string, string> StringMap(JsonElement root, string name,
        IEqualityComparer<string> comparer)
    {
        if (Field(root, name) is not { } element) return new Dictionary<string, string>(comparer);
        if (element.ValueKind != JsonValueKind.Object)
            throw new BoothConfigException($"{name} must be an object.");
        var map = new Dictionary<string, string>(comparer);
        foreach (var property in element.EnumerateObject())
        {
            if (string.IsNullOrWhiteSpace(property.Name))
                throw new BoothConfigException($"{name} keys must not be empty.");
            if (property.Value.ValueKind != JsonValueKind.String)
                throw new BoothConfigException($"{name}.{property.Name} must be a string.");
            map[property.Name] = property.Value.GetString() ?? "";
        }
        return map;
    }
}

public static class BoothSchedule
{
    /// <summary>
    /// Evaluates the closed/open state in the outlet timezone. Overrides win over
    /// everything. In auto mode a closed date (outlet-local date) closes the booth,
    /// then same-day hours are [open, close) and overnight hours (close &lt; open)
    /// are [open, 24:00) U [00:00, close). Missing hours mean open; open == close is
    /// treated as open all day. A time exactly at open is open; exactly at close is
    /// closed.
    /// </summary>
    public static bool IsClosed(DateTimeOffset nowUtc, string tzId, BoothConfig config)
    {
        ArgumentNullException.ThrowIfNull(config);
        if (string.IsNullOrWhiteSpace(tzId))
            throw new ArgumentException("Outlet timezone is required.", nameof(tzId));
        return IsClosed(nowUtc, TimeZoneInfo.FindSystemTimeZoneById(tzId), config);
    }

    public static bool IsClosed(DateTimeOffset nowUtc, TimeZoneInfo zone, BoothConfig config)
    {
        ArgumentNullException.ThrowIfNull(zone);
        ArgumentNullException.ThrowIfNull(config);
        if (config.OpenOverride == OpenOverride.Closed) return true;
        if (config.OpenOverride == OpenOverride.Open) return false;
        DateTimeOffset local = TimeZoneInfo.ConvertTime(nowUtc, zone);
        DateOnly date = DateOnly.FromDateTime(local.DateTime);
        if (config.ClosedDates.Contains(date)) return true;
        if (config.OpeningHours is not { } hours) return false;
        if (hours.Open == hours.Close) return false;
        TimeOnly time = TimeOnly.FromDateTime(local.DateTime);
        if (hours.Open < hours.Close) return time < hours.Open || time >= hours.Close;
        return time < hours.Open && time >= hours.Close;
    }

    public static TimeOnly LocalTime(DateTimeOffset nowUtc, string tzId)
    {
        if (string.IsNullOrWhiteSpace(tzId))
            throw new ArgumentException("Outlet timezone is required.", nameof(tzId));
        var local = TimeZoneInfo.ConvertTime(nowUtc, TimeZoneInfo.FindSystemTimeZoneById(tzId));
        return TimeOnly.FromDateTime(local.DateTime);
    }
}
