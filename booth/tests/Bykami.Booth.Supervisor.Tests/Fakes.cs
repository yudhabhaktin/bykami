using System.Globalization;
using System.IO.Pipes;
using System.Net;
using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Protocol;
using Bykami.Booth.Supervisor;
using Xunit;

namespace Bykami.Booth.Supervisor.Tests;

internal sealed class FakeCredentialStore : ICredentialStore
{
    private readonly object gate = new();
    private BoothCredential? current;

    public FakeCredentialStore(BoothCredential? initial = null) => current = initial;

    public int LoadCount { get; private set; }
    public int SaveCount { get; private set; }
    public List<BoothCredential> Saved { get; } = [];

    public BoothCredential? Current
    {
        get { lock (gate) return current; }
    }

    public BoothCredential? Load()
    {
        lock (gate)
        {
            LoadCount++;
            return current;
        }
    }

    public void Save(BoothCredential credential)
    {
        lock (gate)
        {
            SaveCount++;
            Saved.Add(credential);
            current = credential;
        }
    }
}

internal sealed record CapturedRequest(
    string Method,
    string PathAndQuery,
    IReadOnlyDictionary<string, string> Headers,
    string Body)
{
    public string Header(string name)
        => Headers.TryGetValue(name, out string? value) ? value : throw new InvalidOperationException("Missing header " + name);
    public bool HasHeader(string name) => Headers.ContainsKey(name);
    public JsonNode Json() => JsonNode.Parse(Body) ?? throw new InvalidDataException("Empty JSON body");
}

internal sealed class FakeApiHandler : HttpMessageHandler
{
    private readonly object gate = new();
    private readonly List<CapturedRequest> requests = [];
    private Func<CapturedRequest, HttpResponseMessage> responder;

    public FakeApiHandler(Func<CapturedRequest, HttpResponseMessage> responder) => this.responder = responder;

    public Func<CapturedRequest, HttpResponseMessage> Responder
    {
        get { lock (gate) return responder; }
        set { lock (gate) responder = value; }
    }

    public IReadOnlyList<CapturedRequest> Requests
    {
        get { lock (gate) return requests.ToList(); }
    }

    public async Task<CapturedRequest> WaitForRequestAsync(Func<CapturedRequest, bool> predicate,
        int occurrence = 1, TimeSpan? timeout = null)
    {
        DateTime deadline = DateTime.UtcNow + (timeout ?? TimeSpan.FromSeconds(5));
        while (true)
        {
            lock (gate)
            {
                List<CapturedRequest> matches = requests.Where(predicate).ToList();
                if (matches.Count >= occurrence) return matches[occurrence - 1];
            }
            if (DateTime.UtcNow >= deadline)
                throw new TimeoutException($"Timed out waiting for request occurrence {occurrence}");
            await Task.Delay(10);
        }
    }

    protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,
        CancellationToken cancellationToken)
    {
        var headers = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase);
        foreach (var header in request.Headers) headers[header.Key] = string.Join(",", header.Value);
        string body = "";
        if (request.Content is not null)
        {
            foreach (var header in request.Content.Headers) headers[header.Key] = string.Join(",", header.Value);
            body = await request.Content.ReadAsStringAsync(cancellationToken);
        }
        var captured = new CapturedRequest(request.Method.Method, request.RequestUri!.PathAndQuery, headers, body);
        Func<CapturedRequest, HttpResponseMessage> respond;
        lock (gate)
        {
            requests.Add(captured);
            respond = responder;
        }
        return respond(captured);
    }
}

internal static class ApiFixtures
{
    public const string Token = "tok_enrolled";
    public const string EnrollSuccess = """
        {
          "server_time": "2026-12-19T04:00:00Z",
          "booth_id": "bth_01",
          "outlet": {
            "id": "out_1",
            "code": "jajag",
            "timezone": "Asia/Jakarta",
            "name": "Jajag #1",
            "address": "Jl. Jajag",
            "latitude": -7.8,
            "longitude": 110.4,
            "active": true
          },
          "token": "tok_enrolled"
        }
        """;

    public static HttpResponseMessage Json(string json, HttpStatusCode status = HttpStatusCode.OK)
    {
        var response = new HttpResponseMessage(status)
        {
            Content = new StringContent(json, Encoding.UTF8, "application/json")
        };
        return response;
    }

    public static string Heartbeat(
        int configVersion = 43,
        string? releaseVersion = "1.4.28",
        string commandsJson = "[]",
        int interval = 30,
        string minVersion = "1.3.0",
        string? serverTime = null)
    {
        string server = serverTime ?? DateTimeOffset.UtcNow.ToString("yyyy-MM-dd'T'HH:mm:ss'Z'", CultureInfo.InvariantCulture);
        string release = releaseVersion is null
            ? "null"
            : $$"""{"version":"{{releaseVersion}}","manifest_b64":"e30=","signature_b64":"c2ln","urls":["https://github.com/example/bykami/releases/download/booth-v{{releaseVersion}}/bykami-booth-{{releaseVersion}}-win-x64.zip"],"urgent":false}""";
        return $$"""
            {
              "server_time": "{{server}}",
              "heartbeat_interval_s": {{interval}},
              "min_version": "{{minVersion}}",
              "booth": {
                "id": "bth_01",
                "name": "Jajag #1",
                "placement": "lantai 1",
                "outlet": {
                  "id": "out_1",
                  "code": "jajag",
                  "timezone": "Asia/Jakarta",
                  "name": "Jajag #1",
                  "address": "Jl. Jajag",
                  "latitude": -7.8,
                  "longitude": 110.4,
                  "active": true
                }
              },
              "config_version": {{configVersion}},
              "release": {{release}},
              "vendor": [],
              "commands": {{commandsJson}}
            }
            """;
    }

    public static string Command(string id, string kind, string args = "{}",
        string expiresAt = "2037-01-10T09:00:00Z")
        => $$"""{"id":"{{id}}","kind":"{{kind}}","args":{{args}},"expires_at":"{{expiresAt}}"}""";
}

internal sealed class PipeTestClient : IAsyncDisposable
{
    private readonly NamedPipeClientStream stream;
    private readonly object gate = new();
    private readonly List<PipeMessage> received = [];
    private readonly SemaphoreSlim signal = new(0);
    private readonly SemaphoreSlim writeGate = new(1, 1);
    private readonly CancellationTokenSource readStop = new();
    private readonly TaskCompletionSource disconnected = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private readonly Task readLoop;

    private PipeTestClient(NamedPipeClientStream stream)
    {
        this.stream = stream;
        readLoop = Task.Run(ReadLoopAsync);
    }

    public static async Task<PipeTestClient> ConnectAsync(string pipeName, TimeSpan? timeout = null)
    {
        var stream = new NamedPipeClientStream(".", pipeName, PipeDirection.InOut, PipeOptions.Asynchronous);
        try
        {
            int milliseconds = (int)(timeout ?? TimeSpan.FromSeconds(5)).TotalMilliseconds;
            await stream.ConnectAsync(milliseconds, TestContext.Current.CancellationToken);
            return new PipeTestClient(stream);
        }
        catch
        {
            await stream.DisposeAsync();
            throw;
        }
    }

    public bool IsDisconnected => disconnected.Task.IsCompleted;

    public async Task SendAsync(PipeMessage message)
    {
        byte[] bytes = Encoding.UTF8.GetBytes(PipeMessageCodec.SerializeLine(message));
        await writeGate.WaitAsync(TestContext.Current.CancellationToken);
        try
        {
            await stream.WriteAsync(bytes, TestContext.Current.CancellationToken);
            await stream.FlushAsync(TestContext.Current.CancellationToken);
        }
        finally
        {
            writeGate.Release();
        }
    }

    public async Task SendRawAsync(string text)
    {
        byte[] bytes = Encoding.UTF8.GetBytes(text);
        await writeGate.WaitAsync(TestContext.Current.CancellationToken);
        try
        {
            await stream.WriteAsync(bytes, TestContext.Current.CancellationToken);
            await stream.FlushAsync(TestContext.Current.CancellationToken);
        }
        finally
        {
            writeGate.Release();
        }
    }

    public async Task<T> WaitForAsync<T>(TimeSpan? timeout = null) where T : PipeMessage
    {
        DateTime deadline = DateTime.UtcNow + (timeout ?? TimeSpan.FromSeconds(5));
        while (true)
        {
            lock (gate)
            {
                int index = received.FindIndex(message => message is T);
                if (index >= 0)
                {
                    var found = (T)received[index];
                    received.RemoveAt(index);
                    return found;
                }
            }
            TimeSpan remaining = deadline - DateTime.UtcNow;
            if (remaining <= TimeSpan.Zero)
                throw new TimeoutException($"Timed out waiting for pipe message {typeof(T).Name}");
            if (!await signal.WaitAsync(remaining))
                throw new TimeoutException($"Timed out waiting for pipe message {typeof(T).Name}");
        }
    }

    public int Count<T>() where T : PipeMessage
    {
        lock (gate) return received.Count(message => message is T);
    }

    public async Task WaitDisconnectedAsync(TimeSpan timeout)
    {
        try
        {
            await disconnected.Task.WaitAsync(timeout);
        }
        catch (TimeoutException)
        {
            throw new TimeoutException("Pipe client was not disconnected");
        }
    }

    private async Task ReadLoopAsync()
    {
        try
        {
            using var reader = new StreamReader(stream, new UTF8Encoding(false), detectEncodingFromByteOrderMarks: false,
                bufferSize: 4096, leaveOpen: true);
            while (!readStop.IsCancellationRequested)
            {
                string? line = await reader.ReadLineAsync(readStop.Token);
                if (line is null) break;
                if (PipeMessageCodec.TryParse(line, out var message))
                {
                    lock (gate) received.Add(message);
                    signal.Release();
                }
            }
        }
        catch (Exception error) when (error is IOException or ObjectDisposedException or OperationCanceledException)
        {
        }
        finally
        {
            disconnected.TrySetResult();
        }
    }

    public async ValueTask DisposeAsync()
    {
        readStop.Cancel();
        try { await stream.DisposeAsync(); } catch (IOException) { }
        try { await readLoop.WaitAsync(TimeSpan.FromSeconds(2)); } catch (TimeoutException) { }
        readStop.Dispose();
        signal.Dispose();
        writeGate.Dispose();
    }
}

internal sealed class TempRoot : IDisposable
{
    public TempRoot()
    {
        Root = Path.Combine(Path.GetTempPath(), "bykami-supervisor-tests", Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(Root);
    }

    public string Root { get; }

    public void Dispose()
    {
        try
        {
            if (Directory.Exists(Root)) Directory.Delete(Root, recursive: true);
        }
        catch (IOException)
        {
        }
        catch (UnauthorizedAccessException)
        {
        }
    }
}

internal static class TestDefaults
{
    public static string ClientRoot => Path.GetDirectoryName(Environment.ProcessPath!)!;

    public static string PipeName() => "bbt-" + Guid.NewGuid().ToString("N")[..12];

    public static SupervisorOptions Options(string root, string pipeName, TimeSpan? statusTimeout = null,
        string? allowedClientRoot = null) => new()
    {
        Root = root,
        PipeName = pipeName,
        AllowedClientRoot = allowedClientRoot ?? ClientRoot,
        SupervisorVersion = "1.4.27",
        LauncherVersion = "unknown",
        StatusTimeout = statusTimeout ?? TimeSpan.FromMinutes(5),
        WatchdogInterval = TimeSpan.FromMilliseconds(25),
        HeartbeatDefaultInterval = TimeSpan.FromSeconds(30),
        HeartbeatFailureThreshold = 10,
        HeartbeatFailureBackoff = TimeSpan.FromSeconds(120),
        ExitGrace = TimeSpan.FromSeconds(2),
        ApplyJitter = interval => interval,
        DiskFreeGbProvider = () => 120,
        WindowsBuildProvider = () => "10.0.26100.0",
        MachineNameProvider = () => "booth-pc-1",
        FingerprintProvider = () => "machine-fingerprint"
    };

    public static StatusMessage Status(int configVersion = 43, string inventoryHash = "sha256:abc") => new()
    {
        State = BoothState.Idle,
        Devices =
        [
            new StatusDevice
            {
                Role = Bykami.Booth.Core.Devices.DeviceRole.Camera,
                Driver = "canon-edsdk",
                Model = "Canon EOS 200D",
                Health = Bykami.Booth.Core.Devices.HealthState.Ok
            },
            new StatusDevice
            {
                Role = Bykami.Booth.Core.Devices.DeviceRole.Printer,
                Driver = "spooler",
                Model = "DS-RX1",
                Health = Bykami.Booth.Core.Devices.HealthState.Degraded,
                Code = "paper_low",
                LocalOverride = true
            }
        ],
        Media = new StatusMedia { SheetsRemaining = 312, Low = false },
        Outbox = new StatusOutbox { Outbox = 0, Uploads = 3, Print = 0 },
        ConfigVersion = configVersion,
        InventoryHash = inventoryHash,
        Inventory = JsonDocument.Parse("""[{"role":"camera","model":"Canon EOS 200D"}]""").RootElement.Clone()
    };
}
