using System.IO.Compression;
using System.Net;
using System.Net.Http.Headers;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Protocol;
using Bykami.Booth.Supervisor;
using Microsoft.Extensions.Logging;
using Xunit;
using Activity = Bykami.Booth.Core.Activity;

namespace Bykami.Booth.Supervisor.Tests;

internal sealed class FakeClock : TimeProvider
{
    private DateTimeOffset now;

    public FakeClock(DateTimeOffset start) => now = start;

    public override DateTimeOffset GetUtcNow() => now;

    public void Advance(TimeSpan delta) => now += delta;

    public void Set(DateTimeOffset value) => now = value;
}

internal sealed class FakeTimeline
{
    private readonly object gate = new();
    private int delayCount;

    public FakeTimeline(DateTimeOffset start) => Clock = new FakeClock(start);

    public FakeClock Clock { get; }
    public Action<TimeSpan, int>? OnDelay { get; set; }
    public int DelayCount
    {
        get { lock (gate) return delayCount; }
    }

    public Func<TimeSpan, CancellationToken, Task> Delay => (delta, cancellationToken) =>
    {
        cancellationToken.ThrowIfCancellationRequested();
        int count;
        lock (gate) count = ++delayCount;
        OnDelay?.Invoke(delta, count);
        if (delta > TimeSpan.Zero) Clock.Advance(delta);
        return Task.CompletedTask;
    };
}

internal sealed class CapturingLogger : ILogger
{
    private readonly object gate = new();
    private readonly List<(LogLevel Level, string Message)> entries = [];

    public IReadOnlyList<(LogLevel Level, string Message)> Entries
    {
        get { lock (gate) return entries.ToList(); }
    }

    public IDisposable? BeginScope<TState>(TState state) where TState : notnull => null;

    public bool IsEnabled(LogLevel logLevel) => logLevel != LogLevel.None;

    public void Log<TState>(LogLevel logLevel, EventId eventId, TState state, Exception? exception,
        Func<TState, Exception?, string> formatter)
    {
        lock (gate) entries.Add((logLevel, formatter(state, exception)));
    }
}

internal sealed class FakeUpdaterHost : IUpdaterHost
{
    private readonly object gate = new();
    private readonly List<(string State, string? Target, string? Error)> statuses = [];

    public BoothRelease? DesiredRelease { get; set; }
    public string? LastMinimumVersion { get; set; } = "1.3.0";
    public int? KnownConfigVersion { get; set; }
    public string? OutletTimezone { get; set; } = "Asia/Jakarta";
    public Activity Activity { get; set; } = new(false, true, false, false, TimeSpan.FromSeconds(30));
    public int? AppPid { get; set; }
    public long AppHelloCount { get; set; }
    public long WatchdogKillCount { get; set; }
    public bool AppReady { get; set; }
    public string? ReadyVersion { get; set; }

    public IReadOnlyList<(string State, string? Target, string? Error)> Statuses
    {
        get { lock (gate) return statuses.ToList(); }
    }

    public (string? State, string? Target, string? Error) LastStatus
    {
        get
        {
            lock (gate)
            {
                if (statuses.Count == 0) return (null, null, null);
                var last = statuses[^1];
                return (last.State, last.Target, last.Error);
            }
        }
    }

    public Activity GetActivity(DateTimeOffset now) => Activity;

    public void ClearStatuses()
    {
        lock (gate) statuses.Clear();
    }

    public bool IsAppReadyForVersion(string version, DateTimeOffset now)
        => AppReady && string.Equals(ReadyVersion, version, StringComparison.Ordinal);

    public void SetUpdateStatus(string state, string? target, string? error)
    {
        lock (gate) statuses.Add((state, target, error));
    }
}

internal sealed class FakeUpdaterPipe : IUpdaterPipe
{
    private readonly object gate = new();
    private readonly List<PipeMessage> messages = [];

    public Action<PipeMessage>? OnSend { get; set; }
    public bool Result { get; set; } = true;

    public IReadOnlyList<PipeMessage> Messages
    {
        get { lock (gate) return messages.ToList(); }
    }

    public IReadOnlyList<UpdateStatusMessage> UpdateStatuses
        => Messages.OfType<UpdateStatusMessage>().ToList();

    public Task<bool> SendAsync(PipeMessage message, CancellationToken cancellationToken)
    {
        lock (gate) messages.Add(message);
        OnSend?.Invoke(message);
        return Task.FromResult(Result);
    }
}

internal sealed class FakeServiceController : IServiceController
{
    private readonly object gate = new();
    private readonly List<string> calls = [];
    private readonly List<string> imagePaths = [];

    public ServiceState State { get; set; } = ServiceState.Running;
    public bool StopChangesState { get; set; } = true;
    public bool StartChangesState { get; set; } = true;
    public Action<string>? OnChangeImagePath { get; set; }

    public IReadOnlyList<string> Calls
    {
        get { lock (gate) return calls.ToList(); }
    }

    public IReadOnlyList<string> ImagePaths
    {
        get { lock (gate) return imagePaths.ToList(); }
    }

    public void ChangeImagePath(string binaryPath)
    {
        lock (gate)
        {
            imagePaths.Add(binaryPath);
            calls.Add("image");
        }
        OnChangeImagePath?.Invoke(binaryPath);
    }

    public ServiceState QueryState() => State;

    public void Stop()
    {
        lock (gate) calls.Add("stop");
        if (StopChangesState) State = ServiceState.Stopped;
    }

    public void Start()
    {
        lock (gate) calls.Add("start");
        if (StartChangesState) State = ServiceState.Running;
    }
}

internal sealed record DownloadRequest(HttpMethod Method, Uri Uri, string? Range, string? Authorization);

internal sealed class ScriptedDownloadHandler : HttpMessageHandler
{
    private readonly object gate = new();
    private Func<DownloadRequest, HttpResponseMessage> responder;
    private readonly List<DownloadRequest> requests = [];

    public ScriptedDownloadHandler(Func<DownloadRequest, HttpResponseMessage> responder)
        => this.responder = responder;

    public Func<DownloadRequest, HttpResponseMessage> Responder
    {
        get { lock (gate) return responder; }
        set { lock (gate) responder = value; }
    }

    public IReadOnlyList<DownloadRequest> Requests
    {
        get { lock (gate) return requests.ToList(); }
    }

    public static HttpResponseMessage Bytes(byte[] bytes, HttpStatusCode status = HttpStatusCode.OK)
        => new(status) { Content = new ByteArrayContent(bytes) };

    public static HttpResponseMessage ServeRanges(byte[] bytes, DownloadRequest request,
        bool forceOk = false, string? overrideRangeHeader = null)
    {
        if (!forceOk && request.Range is not null)
        {
            string text = request.Range.Replace("bytes=", "", StringComparison.Ordinal);
            int dash = text.IndexOf('-');
            if (dash > 0 && int.TryParse(text[..dash], out int start) && start >= 0 && start < bytes.Length)
            {
                byte[] slice = bytes[start..];
                var partial = new HttpResponseMessage(HttpStatusCode.PartialContent)
                {
                    Content = new ByteArrayContent(slice)
                };
                partial.Content.Headers.ContentRange = overrideRangeHeader is null
                    ? new ContentRangeHeaderValue(start, bytes.Length - 1, bytes.Length)
                    : ContentRangeHeaderValue.Parse(overrideRangeHeader);
                return partial;
            }
            if (dash > 0 && int.TryParse(text[..dash], out int atEnd) && atEnd >= bytes.Length)
                return new HttpResponseMessage(HttpStatusCode.RequestedRangeNotSatisfiable);
        }
        return Bytes(bytes);
    }

    protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,
        CancellationToken cancellationToken)
    {
        var recorded = new DownloadRequest(request.Method, request.RequestUri!,
            request.Headers.Range?.ToString(), request.Headers.Authorization?.ToString());
        Func<DownloadRequest, HttpResponseMessage> respond;
        lock (gate)
        {
            requests.Add(recorded);
            respond = responder;
        }
        return Task.FromResult(respond(recorded));
    }
}

internal sealed record SelfTestCall(string ExecutablePath, string Arguments, TimeSpan Timeout);

internal sealed class ReleaseFixture : IDisposable
{
    private ReleaseFixture(ECDsa key, string version, byte[] zipBytes, byte[] launcherBytes,
        byte[] manifestBytes, string signature, BoothRelease release)
    {
        Key = key;
        PublicKeyPem = key.ExportSubjectPublicKeyInfoPem();
        Version = version;
        ZipBytes = zipBytes;
        LauncherBytes = launcherBytes;
        ManifestBytes = manifestBytes;
        Signature = signature;
        Release = release;
    }

    public ECDsa Key { get; }
    public string PublicKeyPem { get; }
    public string Version { get; }
    public byte[] ZipBytes { get; }
    public byte[] LauncherBytes { get; }
    public byte[] ManifestBytes { get; }
    public string Signature { get; }
    public BoothRelease Release { get; }

    public static ReleaseFixture Create(string version = "1.4.28", string minSecure = "1.4.20",
        bool urgent = false, bool manifestUrgent = false, string product = "bykami-booth",
        string? manifestVersion = null, string? extraEntryName = null, byte[]? extraEntryBytes = null,
        string launcherText = "launcher-new", string? zipNameVersion = null)
    {
        var key = ECDsa.Create(ECCurve.NamedCurves.nistP256);
        byte[] launcherBytes = Encoding.UTF8.GetBytes(launcherText);
        byte[] zipBytes = BuildZip(version, launcherBytes, extraEntryName, extraEntryBytes);
        string zipName = $"bykami-booth-{zipNameVersion ?? version}-win-x64.zip";
        string zipHash = Convert.ToHexStringLower(SHA256.HashData(zipBytes));
        string launcherHash = Convert.ToHexStringLower(SHA256.HashData(launcherBytes));
        var manifest = new Manifest("release", product, manifestVersion ?? version, "abcdef0123456789",
            new DateTimeOffset(2026, 12, 19, 12, 0, 0, TimeSpan.Zero), minSecure, 1, new Requirements(22621),
            [new ReleaseFile(zipName, zipBytes.Length, zipHash)], ["1001_spool_job.sql"], launcherHash,
            manifestUrgent);
        var jsonOptions = new JsonSerializerOptions { PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower };
        byte[] manifestBytes = JsonSerializer.SerializeToUtf8Bytes(manifest, jsonOptions);
        byte[] signed = [.. "bykami-booth-manifest-v1\n"u8, .. manifestBytes];
        byte[] signature = key.SignData(signed, HashAlgorithmName.SHA256,
            DSASignatureFormat.IeeeP1363FixedFieldConcatenation);
        string signatureB64 = Convert.ToBase64String(signature);
        var release = new BoothRelease(version, Convert.ToBase64String(manifestBytes), signatureB64,
            [$"https://github.com/example/bykami/releases/download/booth-v{version}/{zipName}"], urgent);
        return new ReleaseFixture(key, version, zipBytes, launcherBytes, manifestBytes, signatureB64, release);
    }

    public ReleaseFixture WithSignature(string signatureB64)
        => new(Key, Version, ZipBytes, LauncherBytes, ManifestBytes, signatureB64,
            Release with { SignatureB64 = signatureB64 });

    public ReleaseFixture WithRelease(BoothRelease release)
        => new(Key, Version, ZipBytes, LauncherBytes, ManifestBytes, Signature, release);

    private static byte[] BuildZip(string version, byte[] launcherBytes, string? extraEntryName,
        byte[]? extraEntryBytes)
    {
        using var stream = new MemoryStream();
        using (var archive = new ZipArchive(stream, ZipArchiveMode.Create, leaveOpen: true))
        {
            AddEntry(archive, "app/Bykami.Booth.App.exe", Encoding.UTF8.GetBytes("app-" + version));
            AddEntry(archive, "supervisor/Bykami.Booth.Supervisor.exe",
                Encoding.UTF8.GetBytes("supervisor-" + version));
            AddEntry(archive, "launcher/Bykami.Booth.Launcher.exe", launcherBytes);
            if (extraEntryName is not null)
                AddEntry(archive, extraEntryName, extraEntryBytes ?? [7, 8, 9]);
        }
        return stream.ToArray();
    }

    private static void AddEntry(ZipArchive archive, string name, byte[] bytes)
    {
        ZipArchiveEntry entry = archive.CreateEntry(name, CompressionLevel.Optimal);
        entry.LastWriteTime = new DateTimeOffset(2000, 1, 1, 0, 0, 0, TimeSpan.Zero);
        using Stream output = entry.Open();
        output.Write(bytes);
    }

    public void Dispose() => Key.Dispose();
}

internal sealed class UpdateTestContext : IDisposable
{
    public static readonly DateTimeOffset InWindowInstant = new(2026, 12, 19, 16, 30, 0, TimeSpan.Zero);

    private readonly TempRoot root = new();

    public UpdateTestContext(DateTimeOffset? start = null)
    {
        Timeline = new FakeTimeline(start ?? InWindowInstant);
        Host = new FakeUpdaterHost();
        Pipe = new FakeUpdaterPipe();
        Service = new FakeServiceController();
        ConfigHandler = new FakeApiHandler(_ => ApiFixtures.Json("""{"error":"not found"}""", HttpStatusCode.NotFound));
        DownloadHandler = new ScriptedDownloadHandler(_ => ScriptedDownloadHandler.Bytes([], HttpStatusCode.NotFound));
    }

    public string Root => root.Root;
    public FakeTimeline Timeline { get; }
    public FakeUpdaterHost Host { get; }
    public FakeUpdaterPipe Pipe { get; }
    public FakeServiceController Service { get; }
    public FakeApiHandler ConfigHandler { get; }
    public ScriptedDownloadHandler DownloadHandler { get; }
    public CapturingLogger Logger { get; } = new();
    public List<SelfTestCall> SelfTests { get; } = [];
    public List<(string Executable, IReadOnlyList<string> Arguments)> Launches { get; } = [];
    public List<int> Kills { get; } = [];
    public Dictionary<int, bool> Alive { get; } = [];
    public Func<int, bool>? ProcessAliveOverride { get; set; }
    public Func<string, LiveSessionProbeResult> LiveSessionChecker { get; set; } = _ => LiveSessionProbeResult.None;
    public Func<string, string, TimeSpan, Task<SelfTestResult>> SelfTest { get; set; } = (_, _, _) =>
        Task.FromResult(new SelfTestResult(true, 0));
    public UpdaterOptions Options { get; set; } = DefaultOptions();

    public static UpdaterOptions DefaultOptions() => new()
    {
        CheckInterval = TimeSpan.FromSeconds(1),
        SelfTestTimeout = TimeSpan.FromSeconds(60),
        AppExitTimeout = TimeSpan.FromSeconds(1),
        HelloTimeout = TimeSpan.FromSeconds(2),
        Probation = TimeSpan.FromSeconds(1),
        PollInterval = TimeSpan.FromMilliseconds(100),
        ConfigRefreshInterval = TimeSpan.FromMinutes(5),
        MaxDownloadAttempts = 2,
        DownloadRetryDelay = TimeSpan.FromMilliseconds(100),
        ServiceStopTimeout = TimeSpan.FromSeconds(1),
        ServiceStartTimeout = TimeSpan.FromSeconds(1),
        ServicePollInterval = TimeSpan.FromMilliseconds(50)
    };

    public void SeedRoot(string current, string? floor = null, string? previous = null,
        IReadOnlyList<string>? bad = null, string? pointer = null, string stage = UpdateStages.Idle,
        string? pending = null, int attempts = 0)
    {
        var state = new UpdateState
        {
            Current = current,
            Previous = previous,
            Pending = pending,
            Attempts = attempts,
            Bad = bad ?? [],
            Floor = floor ?? current,
            Stage = stage,
            Since = Timeline.Clock.GetUtcNow(),
            LastError = null
        };
        UpdateStateStore.Save(UpdateStateStore.UpdateStatePath(Root), state);
        UpdateStateStore.WriteCurrentVersion(Root, pointer ?? current);
        Directory.CreateDirectory(Path.Combine(Root, "versions"));
    }

    public void WriteLauncher(string text)
        => File.WriteAllText(Path.Combine(Root, "Bykami.Booth.Launcher.exe"), text);

    public void WriteVersionDir(string version, bool supervisorExe = true)
    {
        Directory.CreateDirectory(Path.Combine(Root, "versions", version, "supervisor"));
        if (supervisorExe)
            File.WriteAllText(Path.Combine(Root, "versions", version, "supervisor", "Bykami.Booth.Supervisor.exe"),
                "supervisor-" + version);
    }

    public UpdateState ReadState() => UpdateStateStore.Load(UpdateStateStore.UpdateStatePath(Root))!;

    public Updater CreateUpdater(ReleaseFixture fixture, string supervisorVersion = "1.4.27", string? keyPem = null)
    {
        SupervisorOptions options = TestDefaults.Options(Root, TestDefaults.PipeName());
        var withVersion = new SupervisorOptions
        {
            Root = options.Root,
            ApiBaseUrl = options.ApiBaseUrl,
            PipeName = options.PipeName,
            AllowedClientRoot = options.AllowedClientRoot,
            SupervisorVersion = supervisorVersion,
            LauncherVersion = options.LauncherVersion,
            StatusTimeout = options.StatusTimeout,
            WatchdogInterval = options.WatchdogInterval,
            HeartbeatDefaultInterval = options.HeartbeatDefaultInterval,
            HeartbeatJitter = options.HeartbeatJitter,
            HeartbeatFailureThreshold = options.HeartbeatFailureThreshold,
            HeartbeatFailureBackoff = options.HeartbeatFailureBackoff,
            ExitGrace = options.ExitGrace,
            SkewWarning = options.SkewWarning,
            ApplyJitter = options.ApplyJitter,
            DiskFreeGbProvider = options.DiskFreeGbProvider,
            WindowsBuildProvider = options.WindowsBuildProvider,
            MachineNameProvider = options.MachineNameProvider,
            FingerprintProvider = options.FingerprintProvider
        };
        var api = new BoothApiClient(ConfigHandler, new BoothApiOptions
        {
            BaseUrl = new Uri("https://api.test"),
            Version = supervisorVersion,
            Component = BoothComponent.Supervisor,
            TokenProvider = () => "tok_test"
        });
        var dependencies = new UpdaterDependencies
        {
            ReleasePublicKeyPem = keyPem ?? fixture.PublicKeyPem,
            DownloadHandler = DownloadHandler,
            SelfTestRunner = (exe, args, timeout) =>
            {
                SelfTests.Add(new SelfTestCall(exe, args, timeout));
                return SelfTest(exe, args, timeout);
            },
            ServiceController = Service,
            Pipe = Pipe,
            LaunchDetached = (exe, args) => Launches.Add((exe, args.ToArray())),
            IsProcessAlive = pid => ProcessAliveOverride?.Invoke(pid) ??
                (Alive.TryGetValue(pid, out bool alive) && alive),
            KillProcess = pid =>
            {
                Kills.Add(pid);
                Alive[pid] = false;
                return true;
            },
            LiveSessionChecker = path => LiveSessionChecker(path),
            Delay = Timeline.Delay,
            Time = Timeline.Clock,
            Options = Options
        };
        return new Updater(withVersion, Host, api, Logger, dependencies);
    }

    public void Dispose() => root.Dispose();
}

internal static class UpdateTestHttp
{
    public static HttpResponseMessage ConfigJson(int version, string timezone = "Asia/Jakarta",
        string? windowStart = null, string? windowEnd = null)
    {
        string window = windowStart is null || windowEnd is null
            ? ""
            : $",\"update_window\":{{\"start\":\"{windowStart}\",\"end\":\"{windowEnd}\"}}";
        string json = $"{{\"version\":{version},\"outlet\":{{\"id\":\"out_1\",\"code\":\"jajag\",\"name\":\"Jajag\",\"address\":\"Jl. Jajag\",\"timezone\":\"{timezone}\",\"active\":true}}{window},\"features\":{{\"digital_delivery\":true,\"clips\":true,\"payment_mode\":\"cashier\"}}}}";
        HttpResponseMessage response = ApiFixtures.Json(json);
        response.Headers.TryAddWithoutValidation("ETag", "\"" + version + "\"");
        return response;
    }

    public static HttpResponseMessage NotModified(string etag)
    {
        var response = new HttpResponseMessage(HttpStatusCode.NotModified);
        response.Headers.TryAddWithoutValidation("ETag", etag);
        return response;
    }
}
