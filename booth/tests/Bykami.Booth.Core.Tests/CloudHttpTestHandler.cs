using System.Net;
using System.Text;

public sealed record CapturedRequest(
    HttpMethod Method,
    Uri Uri,
    IReadOnlyDictionary<string, string> Headers,
    byte[] Body)
{
    public string Text => Encoding.UTF8.GetString(Body);

    public string Header(string name)
        => Headers.TryGetValue(name, out var value) ? value : throw new InvalidOperationException("Missing header " + name);

    public string? HeaderOrNull(string name)
        => Headers.TryGetValue(name, out var value) ? value : null;

    public bool HasHeader(string name) => Headers.ContainsKey(name);
}

public sealed class FakeHttpHandler : HttpMessageHandler
{
    private readonly Func<CapturedRequest, CancellationToken, Task<HttpResponseMessage>> respond;

    public FakeHttpHandler(Func<CapturedRequest, HttpResponseMessage> respond)
        : this((request, _) => Task.FromResult(respond(request)))
    {
    }

    public FakeHttpHandler(Func<CapturedRequest, CancellationToken, Task<HttpResponseMessage>> respond)
        => this.respond = respond;

    public List<CapturedRequest> Requests { get; } = [];

    protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancellationToken)
    {
        var headers = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase);
        foreach (var header in request.Headers) headers[header.Key] = string.Join(",", header.Value);
        byte[] body = [];
        if (request.Content is not null)
        {
            foreach (var header in request.Content.Headers) headers[header.Key] = string.Join(",", header.Value);
            body = await request.Content.ReadAsByteArrayAsync(cancellationToken);
        }
        var captured = new CapturedRequest(request.Method, request.RequestUri!, headers, body);
        lock (Requests) Requests.Add(captured);
        return await respond(captured, cancellationToken);
    }
}

public static class CloudHttp
{
    public static HttpResponseMessage Json(string json, HttpStatusCode status = HttpStatusCode.OK,
        params (string Name, string Value)[] headers)
    {
        var response = new HttpResponseMessage(status) { Content = new StringContent(json, Encoding.UTF8, "application/json") };
        foreach (var (name, value) in headers) response.Headers.TryAddWithoutValidation(name, value);
        return response;
    }

    public static HttpResponseMessage Empty(HttpStatusCode status, params (string Name, string Value)[] headers)
    {
        var response = new HttpResponseMessage(status);
        foreach (var (name, value) in headers) response.Headers.TryAddWithoutValidation(name, value);
        return response;
    }
}
