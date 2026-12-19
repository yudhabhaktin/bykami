using System.Net;
using System.Threading.Channels;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Devices.Fallback;
using Bykami.Booth.Devices.Sim;
using Xunit;

namespace Bykami.Booth.Devices.Tests;

public sealed class FallbackTests : Contract
{
    [Fact]
    public async Task ManualShutterRequiresWritableFolder()
    {
        var folder = Directory.CreateDirectory(Path.Combine(Root, "hot")).FullName;
        await using var camera = await Open<ICamera>(new HotFolderDriver(folder), new());
        Assert.Equal(folder, camera.Descriptor.Facts["path"]);
        Assert.Equal(new CameraCapabilities(false, null, false, true, false), camera.Capabilities);
        Assert.Equal(new CaptureOutcome.Waiting("hotfolder"), await camera.CaptureAsync(new("s"), Token));
        Assert.Empty(Directory.GetFiles(folder));
        Directory.Delete(folder);
        var health = await camera.ProbeAsync(Token);
        Assert.Equal(HealthState.Missing, health.State);
        Assert.Equal("hotfolder", health.Code);
        Assert.IsType<CaptureOutcome.Refused>(await camera.CaptureAsync(new("s"), Token));
        Directory.CreateDirectory(folder);
        Assert.Equal(HealthState.Ok, (await camera.ProbeAsync(Token)).State);
    }

    [Fact]
    public async Task FileInPlaceOfFolderIsFaulted()
    {
        var path = Path.Combine(Root, "hot");
        File.WriteAllText(path, "occupied");
        var driver = new HotFolderDriver(path);
        var candidate = await driver.DiscoverAsync(Token).SingleAsync(Token);
        await using var camera = (ICamera)await driver.OpenAsync(
            new(driver.Role, driver.Id, candidate.Match, new()), Token);
        Assert.Equal(HealthState.Faulted, (await camera.ProbeAsync(Token)).State);
        Assert.Equal("hotfolder", camera.Health.Code);
        Assert.IsType<CaptureOutcome.Refused>(await camera.CaptureAsync(new("s"), Token));
        Assert.Equal("occupied", File.ReadAllText(path));
    }

    private sealed class Handler(Func<HttpResponseMessage> reply) : HttpMessageHandler
    {
        public List<(HttpMethod Method, string Url)> Requests { get; } = [];
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct)
        {
            Requests.Add((request.Method, request.RequestUri!.OriginalString));
            return Task.FromResult(reply());
        }
    }

    [Fact]
    public async Task OnlyCaptureFiresDefaultUrl()
    {
        using var handler = new Handler(() => new(HttpStatusCode.NoContent));
        bool online = true;
        var driver = new DigiCamControlDriver((address, _) =>
        {
            Assert.Equal("http://127.0.0.1:5513/?slc=capturenoaf", address.AbsoluteUri);
            return Task.FromResult(online);
        }, handler);
        await using var camera = await Open<ICamera>(driver, new());
        Assert.Equal(new CameraCapabilities(false, null, true, false, false), camera.Capabilities);
        online = false;
        Assert.Empty(await driver.DiscoverAsync(Token).ToArrayAsync(Token));
        var health = await camera.ProbeAsync(Token);
        Assert.Equal(HealthState.Faulted, health.State);
        Assert.Equal("unreachable", health.Code);
        Assert.Empty(handler.Requests);
        online = true;
        Assert.Equal(new CaptureOutcome.Waiting(driver.Id), await camera.CaptureAsync(new("s"), Token));
        Assert.Equal((HttpMethod.Get, DigiCamControlDriver.DefaultUrl), Assert.Single(handler.Requests));
        Assert.Equal(HealthState.Ok, camera.Health.State);
    }

    private static Binding Bind(string url) => new(DeviceRole.Camera, "digicamcontrol",
        new(null, null, null, null), new() { ["url"] = url, ["model"] = "Studio" });

    [Theory]
    [InlineData("")]
    [InlineData("localhost:5513")]
    [InlineData("ftp://box/fire")]
    [InlineData("http:///fire")]
    [InlineData("://nope")]
    public async Task InvalidUrl(string url)
    {
        var driver = new DigiCamControlDriver();
        await Assert.ThrowsAsync<ArgumentException>(() => driver.OpenAsync(Bind(url), Token).AsTask());
    }

    [Theory]
    [InlineData(200, null)]
    [InlineData(302, "HTTP 302")]
    [InlineData(503, "HTTP 503")]
    [InlineData(-1, "offline")]
    [InlineData(-2, "timeout")]
    public async Task ConfiguredShutter(int status, string? failure)
    {
        const string url = "https://studio.invalid:9911/fire?mode=a%20b&slc=capturenoaf";
        using var handler = new Handler(() => status switch
        {
            -1 => throw new HttpRequestException("offline"),
            -2 => throw new TaskCanceledException(),
            _ => new((HttpStatusCode)status)
        });
        var driver = new DigiCamControlDriver((uri, _) => Task.FromResult(uri.OriginalString == url), handler);
        await using var camera = (ICamera)await driver.OpenAsync(Bind(url), Token);
        Assert.Equal("Studio", camera.Descriptor.Model);
        Assert.Equal(HealthState.Ok, (await camera.ProbeAsync(Token)).State);
        DeviceHealth? changed = null;
        camera.HealthChanged += h => changed = h;
        var outcome = await camera.CaptureAsync(new("s"), Token);
        Assert.Equal((HttpMethod.Get, url), Assert.Single(handler.Requests));
        if (failure == null) Assert.Equal(new CaptureOutcome.Waiting(driver.Id), outcome);
        else
        {
            Assert.Equal(new CaptureOutcome.Failed("trigger", failure), outcome);
            Assert.Equal(HealthState.Faulted, changed?.State);
        }
    }

    [Theory]
    [InlineData(true)]
    [InlineData(false)]
    public async Task MatchBufferedLandingDuringTrigger(bool waiting)
    {
        var arrivals = Channel.CreateUnbounded<(string, Photo)>();
        Photo shot = new("s", "first", "", 1, 1, 1, 0);
        arrivals.Writer.TryWrite(("expected.jpg", shot with { Session = "other" }));
        arrivals.Writer.TryWrite(("random.jpg", shot));
        arrivals.Writer.TryWrite(("expected.jpg", shot with { Hash = "second" }));
        CaptureOutcome outcome = waiting ? new CaptureOutcome.Waiting("external")
            : new CaptureOutcome.Accepted("expected.jpg", "sim-camera");
        var photo = await CaptureWait.NextAsync(arrivals.Reader, "s", outcome, Token);
        Assert.Equal(waiting ? "first" : "second", photo.Hash);
    }

    [Theory]
    [InlineData(true)]
    [InlineData(false)]
    public async Task WaitStopsCleanly(bool timeout)
    {
        using var stop = CancellationTokenSource.CreateLinkedTokenSource(Token);
        var arrivals = Channel.CreateUnbounded<(string, Photo)>();
        var wait = CaptureWait.NextAsync(arrivals.Reader, "s", new CaptureOutcome.Waiting("external"), stop.Token);
        if (timeout) stop.CancelAfter(20);
        else stop.Cancel();
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => wait);
    }

    [Fact]
    public async Task AmbiguousDiscoveryNeedsCloudOrTechnician()
    {
        Directory.CreateDirectory(Path.Combine(Root, "hot"));
        await using var flow = await App.SimFlow.OpenAsync(Root, false, (_, _) => Task.FromResult(true));
        Assert.Null(flow.Camera);
        Assert.Equal(HealthState.Missing, flow.CreateStatusSnapshot(DateTimeOffset.UtcNow).Devices
            .Single(d => d.Role == DeviceRole.Camera).Health);
        var config = BoothConfig.Parse("""{"version":1,"desired_drivers":{"camera":"digicamcontrol"}}""");
        await flow.ApplyConfigAsync(config, Token);
        Assert.Equal("digicamcontrol", flow.Camera!.Descriptor.DriverId);
        flow.Settings.Camera = "hotfolder";
        await flow.ApplyConfigAsync(config, Token);
        Assert.Equal("hotfolder", flow.Camera.Descriptor.DriverId);
        Assert.DoesNotContain("sim-camera", flow.CameraChoices);
    }

    [Fact]
    public async Task ManualCaptureReturnsDerivedPhotoFromConfiguredFolder()
    {
        var folder = Directory.CreateDirectory(Path.Combine(Root, "data", "inbox")).FullName;
        new DeviceSettings { Camera = "hotfolder", DataRoot = "data", HotFolder = "inbox" }.Save(Root);
        await using var flow = await App.SimFlow.OpenAsync(Root, true, (_, _) => Task.FromResult(false));
        await flow.Buy();
        flow.Settle();
        await flow.Poll();
        var capture = flow.CaptureAsync(Token);
        await using var tether = await Open<ICamera>(new CameraDriver(folder), new());
        await tether.CaptureAsync(new(flow.CurrentSession!), Token);
        var path = await capture.WaitAsync(TimeSpan.FromSeconds(10), Token);
        Assert.True(File.Exists(path));
        Assert.Contains("derived", path);
        flow.LeaveCapture();
        var photo = Assert.Single(flow.Db.Photos(flow.CurrentSession));
        Assert.Null(flow.Db.ByPhoto(flow.Db.PhotoId(photo.Hash)!));
        Assert.Empty(Directory.GetFiles(folder));
    }
}
