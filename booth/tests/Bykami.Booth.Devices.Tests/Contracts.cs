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
    public async Task MonitorCancelsAtDeadlineAndDistinguishesRestart()
    {
        await using var printer = await Open<IPrinter>(new PrinterDriver(Root), new() { ["stall"] = true });
        var ticket = await printer.SubmitAsync(Sheet(), Token);
        string? attention = null;
        var result = await App.SimFlow.MonitorAsync(printer, ticket, TimeSpan.Zero, true, s => attention = s, Token);
        Assert.Equal("stall", attention);
        Assert.Equal(PrintState.Failed, result.State);
        Assert.Equal("cancelled", (await printer.PollAsync(ticket, Token)).Reason);
        var missing = ticket with { JobId = 99 };
        Assert.Equal(new PrintProgress(PrintState.Failed, "interrupted"),
            await App.SimFlow.MonitorAsync(printer, missing, TimeSpan.Zero, true, _ => { }, Token));
        Assert.Equal(PrintState.Done,
            (await App.SimFlow.MonitorAsync(printer, missing, TimeSpan.Zero, false, _ => { }, Token)).State);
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
    public async Task ExplicitSpoolerBindingFailsClosedWithoutQueues()
    {
        new Core.DeviceSettings { Printer = "spooler", Queue = "", CutQueue = "", StripMode = "DriverPairs2x6" }.Save(Root);
        await using var flow = await App.SimFlow.OpenAsync(Root, false, (_, _) => Task.FromResult(false));
        Assert.Equal(StripMode.DriverPairs2x6, flow.Printer!.Capabilities.Strip);
        Assert.Equal(HealthState.Faulted, flow.Printer.Health.State);
        Assert.Null(await flow.Printer.ReadMediaAsync(Token));
        Assert.False(flow.Available);
    }

    [Fact]
    public async Task NoImplicitSimulator()
    {
        await using var flow = await App.SimFlow.OpenAsync(Root, false, (_, _) => Task.FromResult(false));
        Assert.False(flow.Ready);
        Assert.Equal("hotfolder", flow.Camera!.Descriptor.DriverId);
        Assert.Equal(HealthState.Missing, flow.Camera.Health.State);
        Assert.Null(flow.Printer);
        await Assert.ThrowsAsync<InvalidOperationException>(() => flow.Buy());
        Assert.Null(flow.Db.Live);
    }

    [Fact]
    public async Task RecoverDuringCountdownAndRetryPrint()
    {
        new Core.DeviceSettings { Stall = true }.Save(Root);
        await using var flow = await App.SimFlow.OpenAsync(Root, true);
        await flow.Buy();
        flow.Settle();
        Assert.Equal(ChargeState.Settled, (await flow.Poll()).State);
        var ui = new Core.Kiosk();
        ui.Navigate(Core.Step.Session);
        ui.Navigate(Core.Step.Capture);
        ui.Count(true);
        var sim = Assert.IsAssignableFrom<ISimCamera>(flow.Camera);
        sim.Disconnect(true);
        ui.Tick(6000, flow.Camera!.Health.State == HealthState.Ok);
        Assert.Equal(5000, ui.Countdown);
        sim.Disconnect(false);
        ui.Tick(5000, flow.Camera.Health.State == HealthState.Ok);
        Assert.Equal(0, ui.Countdown);
        string photo = await flow.CaptureAsync(Token);
        var frame = Imaging.Template.Builtin().Single(t => t.Id == flow.Offer.TemplateId);
        await flow.Print(frame, Enumerable.Repeat(photo, frame.Cells.Length).ToArray(), "asli", true);
        Assert.NotNull(flow.Job);
        await flow.ResolveJob(true);
        Assert.Null(flow.Job);
        Assert.Equal(1, flow.Printed);
        Assert.Equal(699, flow.Db.Remaining);
    }

    [Fact]
    public async Task CancelAndPreflight()
    {
        await using var flow = await App.SimFlow.OpenAsync(Root, true);
        await flow.Buy();
        await flow.CancelCharge();
        Assert.Null(flow.Db.Live);
        Assert.Equal(ChargeState.Failed, (await flow.Poll()).State);
        flow.Db.Adjust(-Core.Store.RollSheets, "test");
        await Assert.ThrowsAsync<InvalidOperationException>(() => flow.Buy());
        flow.Db.LoadRoll();
        var camera = Assert.IsAssignableFrom<ISimCamera>(flow.Camera);
        camera.Disconnect(true);
        await Assert.ThrowsAsync<InvalidOperationException>(() => flow.Buy());
        Assert.Null(flow.Db.Live);
        camera.Disconnect(false);
        await flow.Print(Imaging.Template.Builtin().First(), [], "asli", false, true);
        Assert.Equal(Core.Store.RollSheets - 1, flow.Db.Remaining);
        Assert.Contains("test print", File.ReadAllText(Path.Combine(Root, "operator.log")));
    }

    [Fact]
    public async Task TwoSessionsUseIngestAndDerive()
    {
        await using var flow = await App.SimFlow.OpenAsync(Root, true);
        await flow.SelfTestAsync();
        await flow.SelfTestAsync();
        Assert.Empty(Directory.GetFiles(Path.Combine(Root, "hot")));
    }
}
