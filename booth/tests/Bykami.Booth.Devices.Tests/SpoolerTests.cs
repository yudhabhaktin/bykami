using Bykami.Booth.Core;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Devices.Windows;
using Xunit;

namespace Bykami.Booth.Devices.Tests;

public class SpoolerTests
{
    [Fact]
    public void WindowsAbi() => Native.VerifyLayouts();

    [Theory]
    [InlineData(0,0,PrintState.Queued,null)]
    [InlineData(16,0,PrintState.Printing,null)]
    [InlineData(128,16,PrintState.Done,null)]
    [InlineData(256,0,PrintState.Failed,"cancelled")]
    [InlineData(2,0,PrintState.Failed,"job_error")]
    [InlineData(66,0,PrintState.Stalled,"paper_out")]
    [InlineData(2,0x400000,PrintState.Stalled,"door_open")]
    [InlineData(16,128,PrintState.Stalled,"offline")]
    [InlineData(0,16,PrintState.Stalled,"paper_out")]
    public void Status(int job, int printer, PrintState state, string? reason) =>
        Assert.Equal(new PrintProgress(state, reason), Spooler.Map(job,printer));

    [Fact]
    public void TwoQueuesAndTwoStripModes()
    {
        Assert.Throws<InvalidOperationException>(() => PrintSpec.QueueFor(true,"standard",null));
        Assert.Throws<InvalidOperationException>(() => PrintSpec.QueueFor(false,null,"cut"));
        Assert.Equal("cut", PrintSpec.QueueFor(true,"standard","cut"));
        var pair = Spooler.Page(Layout.Strip2x6, StripMode.DriverPairs2x6);
        var twoUp = Spooler.Page(Layout.Strip2x6, StripMode.App4x6TwoUp);
        Assert.False(pair.Fits(1200,1800,300,300));
        Assert.True(pair.Fits(648,3600,300,600));
        Assert.False(pair.Fits(649,3600,300,600));
        Assert.True(twoUp.Fits(1200,1800,300,300));
        Assert.True(twoUp.Fits(0,0,0,0));
        Assert.Equal(2, pair.Fed(3));
    }
}
