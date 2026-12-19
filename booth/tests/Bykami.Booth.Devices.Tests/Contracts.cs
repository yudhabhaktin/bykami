using System.Text.Json.Nodes;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Devices.Sim;
using SkiaSharp;
using Xunit;
namespace Bykami.Booth.Devices.Tests;

public abstract class Contract : IDisposable
{
    protected readonly string Root = Directory.CreateTempSubdirectory().FullName;
    protected CancellationToken Token => TestContext.Current.CancellationToken;
    public void Dispose() => Directory.Delete(Root, true);

    protected async Task<T> Open<T>(IDeviceDriver driver, JsonObject settings) where T : IDevice
    {
        var found = await driver.DiscoverAsync(Token).SingleAsync(Token);
        Assert.Equal(driver.Id, found.Descriptor.DriverId);
        Assert.Equal(driver.Role, found.Descriptor.Role);
        var device = await driver.OpenAsync(new(driver.Role, driver.Id, found.Match, settings), Token);
        Assert.Equal(found.Descriptor, device.Descriptor);
        Assert.Equal(HealthState.Ok, (await device.ProbeAsync(Token)).State);
        return Assert.IsAssignableFrom<T>(device);
    }
}

public sealed class CameraContract : Contract
{
    [Fact]
    public async Task CaptureAndDisconnect()
    {
        await using var camera = await Open<ICamera>(new CameraDriver(Root), new() { ["disconnectAfter"] = 1, ["fps"] = 30 });
        Assert.Equal(new CameraCapabilities(true, (960,640), true, false, true), camera.Capabilities);
        var frame = await camera.LiveViewAsync(Token).FirstAsync(Token);
        using var preview = SKBitmap.Decode(frame.Jpeg.Span);
        Assert.Equal(new SKSizeI(960,640), preview.Info.Size);
        var result = Assert.IsType<CaptureOutcome.Accepted>(await camera.CaptureAsync(new("session"), Token));
        Assert.Equal("sim-camera", result.Source);
        Assert.Equal(Path.Combine(Root, result.ExpectedFileName), Assert.Single(Directory.GetFiles(Root)));
        using var image = SKBitmap.Decode(Path.Combine(Root, result.ExpectedFileName));
        Assert.Equal(2880, image.Width);
        Assert.IsType<CaptureOutcome.Refused>(await camera.CaptureAsync(new("session"), Token));
        Assert.Equal(HealthState.Missing, camera.Health.State);
    }

    [Fact]
    public async Task FailureDoesNotPublish()
    {
        await using var camera = await Open<ICamera>(new CameraDriver(Root), new() { ["failureRate"] = 1d, ["latencyMs"] = 1 });
        Assert.IsType<CaptureOutcome.Failed>(await camera.CaptureAsync(new("session"), Token));
        Assert.Empty(Directory.GetFiles(Root));
    }
}

public sealed class PrinterContract : Contract
{
    private sealed class Clock : TimeProvider
    {
        public DateTimeOffset Now = DateTimeOffset.UnixEpoch;
        public override DateTimeOffset GetUtcNow() => Now;
    }

    private PrintRequest Sheet()
    {
        string path = Path.Combine(Root, "page.jpg");
        File.WriteAllText(path, "sheet");
        return new(path, Layout.FourR, 1, false);
    }

    [Fact]
    public async Task CompletionConsumesOnce()
    {
        var clock = new Clock();
        await using var printer = await Open<IPrinter>(new PrinterDriver(Root, clock),
            new() { ["speedFactor"] = 2d, ["media"] = 3, ["paperOutAfter"] = 1 });
        var ticket = await printer.SubmitAsync(Sheet(), Token);
        Assert.Equal("sheet", File.ReadAllText(Assert.Single(Directory.GetFiles(Path.Combine(Root, "sim-prints")))));
        Assert.Equal(PrintState.Printing, (await printer.PollAsync(ticket, Token)).State);
        clock.Now = clock.Now.AddMilliseconds(6200);
        for (int i = 0; i < 2; i++) Assert.Equal(PrintState.Done, (await printer.PollAsync(ticket, Token)).State);
        Assert.Equal(2, (await printer.ReadMediaAsync(Token))!.Remaining);
        var next = await printer.SubmitAsync(Sheet(), Token);
        Assert.Equal(new PrintProgress(PrintState.Stalled, "paper_out"), await printer.PollAsync(next, Token));
    }

    [Fact]
    public async Task CancelStalledJob()
    {
        await using var printer = await Open<IPrinter>(new PrinterDriver(Root), new() { ["stall"] = true });
        Assert.Null(await printer.ReadMediaAsync(Token));
        var ticket = await printer.SubmitAsync(Sheet(), Token);
        Assert.Equal(PrintState.Stalled, (await printer.PollAsync(ticket, Token)).State);
        await printer.CancelAsync(ticket, Token);
        Assert.Equal(PrintState.Failed, (await printer.PollAsync(ticket, Token)).State);
        Assert.Equal(PrintState.Gone, (await printer.PollAsync(ticket with { JobId = 99 }, Token)).State);
    }
}

public sealed class HostContract : Contract
{
    [Fact]
    public async Task TwoSessionsUseIngestAndDerive()
    {
        await using var flow = await App.SimFlow.OpenAsync(Root);
        await flow.SelfTestAsync();
        await flow.SelfTestAsync();
        Assert.Empty(Directory.GetFiles(Path.Combine(Root, "hot")));
    }
}
