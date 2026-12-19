using System.Globalization;
using System.Net;
using System.Net.Http.Headers;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace Bykami.Booth.Core.Cloud;

public sealed class BoothApiOptions
{
    public const string DefaultBaseUrl = "https://app.bykami.id";

    public Uri BaseUrl { get; init; } = new(DefaultBaseUrl);
    public required string Version { get; init; }
    public required BoothComponent Component { get; init; }
    public Func<string?>? TokenProvider { get; init; }
}

public sealed class BoothApiClient
{
    public const int MaxDiagnosticsBytes = 10 << 20;
    public const int MaxFrameArtworkBytes = 8 << 20;

    private static readonly JsonSerializerOptions Json = new()
    {
        Converters =
        {
            new Rfc3339DateTimeOffsetConverter(),
            new JsonStringEnumConverter(JsonNamingPolicy.SnakeCaseLower, allowIntegerValues: false)
        }
    };

    private readonly HttpClient http;
    private readonly BoothApiOptions options;
    private readonly Uri root;
    private readonly string component;

    public BoothApiClient(HttpClient http, BoothApiOptions options)
    {
        ArgumentNullException.ThrowIfNull(http);
        ArgumentNullException.ThrowIfNull(options);
        if (string.IsNullOrWhiteSpace(options.Version) || options.Version.AsSpan().IndexOfAny('\r', '\n') >= 0)
            throw new ArgumentException("Booth version is required and must be a single header value.", nameof(options));
        if (options.BaseUrl is null || !options.BaseUrl.IsAbsoluteUri ||
            options.BaseUrl.Scheme is not ("http" or "https") ||
            !string.IsNullOrEmpty(options.BaseUrl.Query) || !string.IsNullOrEmpty(options.BaseUrl.Fragment))
            throw new ArgumentException("Base URL must be an absolute HTTP(S) URL without query or fragment.", nameof(options));
        component = options.Component switch
        {
            BoothComponent.Supervisor => "supervisor",
            BoothComponent.App => "app",
            _ => throw new ArgumentException("Unknown booth component.", nameof(options))
        };
        this.http = http;
        this.options = options;
        root = options.BaseUrl.AbsoluteUri.EndsWith('/') ? options.BaseUrl : new Uri(options.BaseUrl.AbsoluteUri + "/");
    }

    public BoothApiClient(HttpMessageHandler handler, BoothApiOptions options, bool disposeHandler = false)
        : this(new HttpClient(handler, disposeHandler), options)
    {
    }

    public async Task<BoothEnrollment> EnrollAsync(string code, MachineInfo machine, CancellationToken ct = default)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(code);
        ArgumentNullException.ThrowIfNull(machine);
        var key = "enroll-" + HashKey(code.Trim().ToUpperInvariant());
        using var request = CreateRequest(HttpMethod.Post, "v1/booth/enroll", authenticated: false, idempotencyKey: key);
        request.Content = JsonContent(new BoothEnrollRequest(code, machine));
        using var response = await SendAsync(request, ct);
        if (!response.IsSuccessStatusCode) throw await ErrorAsync(response, ct);
        var result = await ReadJsonAsync<BoothEnrollment>(response, ct);
        result = result with { ServerTime = result.ServerTime ?? HeaderServerTime(response) };
        if (string.IsNullOrWhiteSpace(result.BoothId) || string.IsNullOrWhiteSpace(result.Token) || result.Outlet is null)
            throw new BoothApiProtocolException("Enrollment response is missing required fields.");
        return result;
    }

    public async Task<HeartbeatResponse> HeartbeatAsync(HeartbeatRequest payload, CancellationToken ct = default)
    {
        ArgumentNullException.ThrowIfNull(payload);
        using var request = CreateRequest(HttpMethod.Post, "v1/booth/heartbeat", authenticated: true);
        request.Content = JsonContent(payload);
        using var response = await SendAsync(request, ct);
        if (!response.IsSuccessStatusCode) throw await ErrorAsync(response, ct);
        var result = await ReadJsonAsync<HeartbeatResponse>(response, ct);
        result = result with { ServerTime = result.ServerTime ?? HeaderServerTime(response) };
        if (result.MinVersion is null || result.Booth is null || result.Booth.Outlet is null ||
            result.Vendor is null || result.Commands is null)
            throw new BoothApiProtocolException("Heartbeat response is missing required fields.");
        return result;
    }

    public async Task<BoothConfigResponse> GetConfigAsync(string? etag = null, CancellationToken ct = default)
    {
        using var request = CreateRequest(HttpMethod.Get, "v1/booth/config", authenticated: true);
        if (!string.IsNullOrEmpty(etag)) request.Headers.TryAddWithoutValidation("If-None-Match", etag);
        using var response = await SendAsync(request, ct);
        var serverTime = HeaderServerTime(response);
        if (response.StatusCode == HttpStatusCode.NotModified)
        {
            var tag = HeaderValue(response, "ETag") ?? etag;
            return new BoothConfigResponse(true, tag, ParseEtagVersion(tag), null, serverTime);
        }
        if (!response.IsSuccessStatusCode) throw await ErrorAsync(response, ct);
        var raw = await ReadBodyAsync(response, ct);
        var headerTag = HeaderValue(response, "ETag");
        var version = ParseEtagVersion(headerTag);
        try
        {
            using var document = JsonDocument.Parse(raw);
            if (document.RootElement.ValueKind != JsonValueKind.Object)
                throw new BoothApiProtocolException("Config response is not a JSON object.");
            if (version is null && document.RootElement.TryGetProperty("version", out var property) &&
                property.TryGetInt32(out var parsed))
                version = parsed;
        }
        catch (JsonException error)
        {
            throw new BoothApiProtocolException("Invalid config JSON response.", error);
        }
        if (version is null) throw new BoothApiProtocolException("Config response is missing a version.");
        return new BoothConfigResponse(false, headerTag ?? $"\"{version}\"", version, raw, serverTime);
    }

    public async Task<string> GetFramesAsync(CancellationToken ct = default)
    {
        using var request = CreateRequest(HttpMethod.Get, "v1/booth/frames", authenticated: true);
        using var response = await SendAsync(request, ct);
        if (!response.IsSuccessStatusCode) throw await ErrorAsync(response, ct);
        return await ReadBodyAsync(response, ct);
    }

    public async Task<byte[]> DownloadFrameAsync(string id, CancellationToken ct = default)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(id);
        using var request = CreateRequest(HttpMethod.Get,
            "v1/booth/frames/" + Uri.EscapeDataString(id), authenticated: true);
        using var response = await SendAsync(request, ct);
        if (!response.IsSuccessStatusCode) throw await ErrorAsync(response, ct);
        if (response.Content is null) return [];
        await using var stream = await response.Content.ReadAsStreamAsync(ct);
        using var buffer = new MemoryStream();
        byte[] chunk = new byte[81920];
        int read;
        while ((read = await stream.ReadAsync(chunk, ct)) > 0)
        {
            if (buffer.Length + read > MaxFrameArtworkBytes)
                throw new BoothApiProtocolException("Frame artwork exceeds the maximum size.");
            buffer.Write(chunk, 0, read);
        }
        return buffer.ToArray();
    }

    public async Task<IReadOnlyList<string>> ReportTemplatesAsync(string outletCode,
        IReadOnlyList<TemplateDesign> designs, CancellationToken ct = default)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(outletCode);
        ArgumentNullException.ThrowIfNull(designs);
        foreach (var design in designs) ArgumentNullException.ThrowIfNull(design);
        IReadOnlyList<TemplateDesign> list = designs.Count == 0 ? Array.Empty<TemplateDesign>() : designs.ToArray();
        using var request = CreateRequest(HttpMethod.Post, "v1/booth/templates", authenticated: true);
        request.Content = JsonContent(new BoothReportRequest(outletCode, list));
        using var response = await SendAsync(request, ct);
        if (!response.IsSuccessStatusCode) throw await ErrorAsync(response, ct);
        var result = await ReadJsonAsync<BoothReportResponse>(response, ct);
        return result.Want ?? Array.Empty<string>();
    }

    public async Task PutTemplateArtAsync(string sha256, byte[] png, CancellationToken ct = default)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(sha256);
        ArgumentNullException.ThrowIfNull(png);
        using var request = CreateRequest(HttpMethod.Put,
            "v1/booth/templates/art/" + Uri.EscapeDataString(sha256), authenticated: true);
        var content = new ByteArrayContent(png);
        content.Headers.ContentType = new MediaTypeHeaderValue("image/png");
        request.Content = content;
        using var response = await SendAsync(request, ct);
        if (response.StatusCode != HttpStatusCode.NoContent) throw await ErrorAsync(response, ct);
    }

    public async Task<BoothEventsResponse> PostEventsAsync(IReadOnlyList<BoothEvent> events, CancellationToken ct = default)
    {
        ArgumentNullException.ThrowIfNull(events);
        foreach (var item in events) ArgumentNullException.ThrowIfNull(item);
        var key = "events-" + HashKey(string.Join('\n', events.Select(item => item.Id)));
        using var request = CreateRequest(HttpMethod.Post, "v1/booth/events", authenticated: true, idempotencyKey: key);
        request.Content = JsonContent(new BoothEventsRequest(events));
        using var response = await SendAsync(request, ct);
        if (!response.IsSuccessStatusCode) throw await ErrorAsync(response, ct);
        var result = await ReadJsonAsync<BoothEventsResponse>(response, ct);
        result = result with { ServerTime = result.ServerTime ?? HeaderServerTime(response) };
        if (result.Accepted is null || result.Duplicates is null)
            throw new BoothApiProtocolException("Events response is missing required fields.");
        return result;
    }

    public async Task<BoothDiagnosticsResponse> PostDiagnosticsAsync(string commandId, byte[] bundle, CancellationToken ct = default)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(commandId);
        ArgumentNullException.ThrowIfNull(bundle);
        if (bundle.Length is 0 or > MaxDiagnosticsBytes)
            throw new ArgumentOutOfRangeException(nameof(bundle), $"Bundle must be between 1 and {MaxDiagnosticsBytes} bytes.");
        using var request = CreateRequest(HttpMethod.Post, "v1/booth/diagnostics", authenticated: true, idempotencyKey: commandId);
        var form = new MultipartFormDataContent();
        form.Add(new StringContent(commandId, Encoding.UTF8), "command_id");
        var file = new ByteArrayContent(bundle);
        file.Headers.ContentType = new MediaTypeHeaderValue("application/zip");
        form.Add(file, "bundle", "bundle.zip");
        request.Content = form;
        using var response = await SendAsync(request, ct);
        if (!response.IsSuccessStatusCode) throw await ErrorAsync(response, ct);
        var result = await ReadJsonAsync<BoothDiagnosticsResponse>(response, ct);
        result = result with { ServerTime = result.ServerTime ?? HeaderServerTime(response) };
        if (string.IsNullOrWhiteSpace(result.CommandId))
            throw new BoothApiProtocolException("Diagnostics response is missing command_id.");
        return result;
    }

    private HttpRequestMessage CreateRequest(HttpMethod method, string path, bool authenticated, string? idempotencyKey = null)
    {
        var request = new HttpRequestMessage(method, new Uri(root, path));
        request.Headers.TryAddWithoutValidation("Bykami-Booth-Version", options.Version);
        request.Headers.TryAddWithoutValidation("Bykami-Booth-Component", component);
        request.Headers.TryAddWithoutValidation("User-Agent", $"bykami-booth/{options.Version}");
        if (authenticated)
        {
            var token = options.TokenProvider?.Invoke();
            if (string.IsNullOrWhiteSpace(token))
                throw new InvalidOperationException("Booth API token is not available.");
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", token);
        }
        if (idempotencyKey is not null) request.Headers.TryAddWithoutValidation("Idempotency-Key", idempotencyKey);
        return request;
    }

    private static StringContent JsonContent<T>(T value)
        => new(JsonSerializer.Serialize(value, Json), Encoding.UTF8, "application/json");

    private async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct)
    {
        try
        {
            return await http.SendAsync(request, HttpCompletionOption.ResponseContentRead, ct);
        }
        catch (OperationCanceledException error) when (!ct.IsCancellationRequested)
        {
            throw new BoothApiTransportException("Booth API request timed out.", timedOut: true, error);
        }
        catch (HttpRequestException error)
        {
            throw new BoothApiTransportException("Booth API request failed.", timedOut: false, error);
        }
        catch (IOException error)
        {
            throw new BoothApiTransportException("Booth API request failed.", timedOut: false, error);
        }
    }

    private static async Task<BoothApiException> ErrorAsync(HttpResponseMessage response, CancellationToken ct)
    {
        var error = response.ReasonPhrase ?? "Unexpected response";
        string? code = null;
        var body = await ReadBodyAsync(response, ct);
        if (!string.IsNullOrWhiteSpace(body))
        {
            try
            {
                var envelope = JsonSerializer.Deserialize<BoothErrorEnvelope>(body, Json);
                if (!string.IsNullOrWhiteSpace(envelope?.Error))
                {
                    error = envelope.Error;
                    code = envelope.Code;
                }
            }
            catch (JsonException)
            {
            }
        }
        if (response.StatusCode == HttpStatusCode.UpgradeRequired || code == "upgrade_required")
            return new BoothUpgradeRequiredException(error, code ?? "upgrade_required");
        return new BoothApiException(response.StatusCode, error, code);
    }

    private static async Task<T> ReadJsonAsync<T>(HttpResponseMessage response, CancellationToken ct) where T : class
    {
        var body = await ReadBodyAsync(response, ct);
        try
        {
            return JsonSerializer.Deserialize<T>(body, Json)
                ?? throw new BoothApiProtocolException($"Empty {typeof(T).Name} response.");
        }
        catch (JsonException error)
        {
            throw new BoothApiProtocolException($"Invalid {typeof(T).Name} response.", error);
        }
    }

    private static async Task<string> ReadBodyAsync(HttpResponseMessage response, CancellationToken ct)
        => response.Content is null ? "" : await response.Content.ReadAsStringAsync(ct);

    private static string? HeaderValue(HttpResponseMessage response, string name)
        => response.Headers.TryGetValues(name, out var values) ? values.FirstOrDefault() : null;

    private static DateTimeOffset? HeaderServerTime(HttpResponseMessage response)
    {
        var value = HeaderValue(response, "Bykami-Server-Time");
        return DateTimeOffset.TryParse(value, CultureInfo.InvariantCulture,
            DateTimeStyles.AssumeUniversal | DateTimeStyles.AdjustToUniversal, out var parsed) ? parsed : null;
    }

    private static int? ParseEtagVersion(string? etag)
    {
        if (string.IsNullOrWhiteSpace(etag)) return null;
        var value = etag.Trim();
        if (value.StartsWith("W/", StringComparison.Ordinal)) value = value[2..];
        if (value.Length >= 2 && value[0] == '"' && value[^1] == '"') value = value[1..^1];
        return int.TryParse(value, NumberStyles.None, CultureInfo.InvariantCulture, out var version) ? version : null;
    }

    private static string HashKey(string value)
        => Convert.ToHexStringLower(SHA256.HashData(Encoding.UTF8.GetBytes(value)));
}
