using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Devices.Windows;
using Xunit;

namespace Bykami.Booth.Devices.Tests;

public sealed class WebcamTests : Contract
{
    sealed class Fake : IWebcamSource
    {
        public event Action<Exception>? Failed;
        public void Remove() => Failed?.Invoke(new IOException("Disconnected", unchecked((int)0x8007048F)));
        public bool Closed { get; private set; }
        public Exception? Error { get; set; }
        public Exception? StartError { get; init; }
        public Task StartAsync(CancellationToken ct) =>
            StartError == null ? Task.CompletedTask : Task.FromException(StartError);
        public LiveFrame? Latest() => Interlocked.Exchange(ref current, null);
        LiveFrame? current;
        public void Push(LiveFrame frame) => current = frame;
        public Task<byte[]> PhotoAsync(CancellationToken ct) =>
            Error == null ? Task.FromResult(Still) : Task.FromException<byte[]>(Error);
        public ValueTask DisposeAsync() { Closed = true; return default; }
    }

    static readonly byte[] Still = [0xff, 0xd8, 1, 0xff, 0xd9];
    static readonly byte[] Preview = [0xff, 0xd8, 2, 0xff, 0xd9];

    [Fact]
    public void SelectionHonorsExplicitIdentity()
    {
        WebcamInfo[] devices = [new("A", "Desk Cam", () => new Fake()), new("B", "USB Color", () => new Fake())];
        Assert.Same(devices[1], WebcamInfo.Select(devices, "B", "Desk"));
        Assert.Same(devices[1], WebcamInfo.Select(devices, null, "b CoL"));
        Assert.Same(devices[0], WebcamInfo.Select(devices, null, null));
        Assert.Null(WebcamInfo.Select([], null, null));
        Assert.Null(WebcamInfo.Select(devices, "removed", "Desk"));
        Assert.Null(WebcamInfo.Select(devices, null, "unknown"));
    }

    [Fact]
    public async Task PublishUniqueJpegsAndFailOnUnwritableDestination()
    {
        for (int i = 0; i < 2; i++)
        {
            var accepted = Assert.IsType<CaptureOutcome.Accepted>(await WebcamFile.PublishAsync(Root, Still, Token));
            Assert.Equal("webcam-mf", accepted.Source);
            Assert.Matches(@"^webcam-[0-9a-f]{32}\.jpg$", accepted.ExpectedFileName);
            var path = Path.Combine(Root, accepted.ExpectedFileName);
            Assert.Equal(Still, File.ReadAllBytes(path));
            Assert.False(File.Exists(path + ".part"));
            var failed = Assert.IsType<CaptureOutcome.Failed>(await WebcamFile.PublishAsync(path, Still, Token));
            Assert.Equal("capture", failed.Code);
        }
        Assert.Equal(2, Directory.GetFiles(Root).Length);
    }

    [Fact]
    public async Task StillThenFreshPreviewFallbackAndRemoval()
    {
        var fake = new Fake();
        WebcamInfo[] devices = [new("a", "Webcam", () => fake)];
        var driver = new WebcamDriver(Root) { Find = _ => Task.FromResult(devices) };
        await using var camera = await Open<ICamera>(driver, new());
        Assert.Equal(new CameraCapabilities(true, (960, 640), true, false, true), camera.Capabilities);
        fake.Push(new(Preview, DateTimeOffset.UtcNow));
        await using var frames = camera.LiveViewAsync(Token).GetAsyncEnumerator(Token);
        Assert.True(await frames.MoveNextAsync());
        Assert.Equal(Preview, frames.Current.Jpeg.ToArray());
        await Assert.ThrowsAsync<InvalidOperationException>(async () => await camera.LiveViewAsync(Token).FirstAsync(Token));
        async Task<byte[]> Shot()
        {
            var result = Assert.IsType<CaptureOutcome.Accepted>(await camera.CaptureAsync(new("s"), Token));
            return File.ReadAllBytes(Path.Combine(Root, result.ExpectedFileName));
        }
        Assert.Equal(Still, await Shot());
        fake.Error = new NotSupportedException();
        Assert.Equal(Preview, await Shot());
        var changes = new List<DeviceHealth>();
        camera.HealthChanged += changes.Add;
        fake.Remove();
        devices = [];
        Assert.Equal(HealthState.Missing, (await camera.ProbeAsync(Token)).State);
        Assert.Equal("missing", Assert.Single(changes).Code);
        Assert.True(fake.Closed);
        Assert.Equal(new CaptureOutcome.Refused("missing"), await camera.CaptureAsync(new("s"), Token));
    }

    [Theory]
    [InlineData(5, "denied")]
    [InlineData(170, "busy")]
    [InlineData(1, "capture")]
    public async Task FailuresDoNotPublish(int error, string code)
    {
        var fake = new Fake { Error = new IOException("failed", unchecked((int)0x80070000) | error) };
        WebcamInfo[] devices = [new("a", "Webcam", () => fake)];
        await using var camera = await Open<ICamera>(new WebcamDriver(Root) { Find = _ => Task.FromResult(devices) }, new());
        fake.Push(new(Preview, DateTimeOffset.UtcNow.AddMinutes(-1)));
        var failure = Assert.IsType<CaptureOutcome.Failed>(await camera.CaptureAsync(new("s"), Token));
        Assert.Equal(code, failure.Code);
        Assert.Equal(HealthState.Faulted, camera.Health.State);
        Assert.Empty(Directory.GetFiles(Root));
    }

    [Fact]
    public async Task InitFaultClosesSourceAndThrottlesRetries()
    {
        var fake = new Fake { StartError = new InvalidOperationException() };
        int opens = 0;
        WebcamInfo[] devices = [new("a", "Webcam", () => { opens++; return fake; })];
        var driver = new WebcamDriver(Root) { Find = _ => Task.FromResult(devices) };
        await using var camera = await driver.OpenAsync(new(driver.Role, driver.Id, new(null, null, null, null), new()), Token);
        Assert.True(fake.Closed);
        Assert.Equal("init", (await camera.ProbeAsync(Token)).Code);
        Assert.Equal(1, opens);
    }

    [Theory]
    [InlineData(true)]
    [InlineData(false)]
    public async Task ExplicitBindingStaysMissingWithoutHardware(bool dev)
    {
        new DeviceSettings { Camera = "webcam-mf", WebcamDevice = "B", WebcamNameHint = "Desk" }.Save(Root);
        await using var flow = await App.SimFlow.OpenAsync(Root, dev, (_, _) => Task.FromResult(false));
        Assert.Equal("webcam-mf", flow.Camera!.Descriptor.DriverId);
        Assert.Equal("B", flow.Camera.Descriptor.Serial);
        Assert.Equal(HealthState.Missing, flow.Camera.Health.State);
    }

    [Fact]
    public async Task CloudWebcamAndLocalOverride()
    {
        await using var flow = await App.SimFlow.OpenAsync(Root, false, (_, _) => Task.FromResult(false));
        await flow.ApplyConfigAsync(BoothConfig.Parse("""{"version":2,"desired_drivers":{"camera":"webcam-mf"}}"""), Token);
        Assert.Equal("webcam-mf", flow.Camera!.Descriptor.DriverId);
        flow.Settings.Camera = "webcam-mf";
        await flow.ApplyConfigAsync(BoothConfig.Parse("""{"version":3,"desired_drivers":{"camera":"hotfolder"}}"""), Token);
        Assert.Equal("webcam-mf", flow.Camera!.Descriptor.DriverId);
    }
}
