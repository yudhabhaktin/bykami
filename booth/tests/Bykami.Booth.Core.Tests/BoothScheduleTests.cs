using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;

public class BoothScheduleTests
{
    private const string Wib = "Asia/Jakarta";

    private static BoothConfig Config(string json) => BoothConfig.Parse(json);

    // 2027-01-10 12:00 WIB (UTC+7).
    private static DateTimeOffset WibTime(int day, int hour, int minute) =>
        new DateTimeOffset(2027, 1, day, hour, minute, 0, TimeSpan.FromHours(7));

    [Fact]
    public void OverrideClosedAndOpenWinOverHoursAndClosedDates()
    {
        var closed = Config("""
            {
              "open_override": "closed",
              "opening_hours": {"open": "00:00", "close": "23:59"},
              "closed_dates": []
            }
            """);
        Assert.True(BoothSchedule.IsClosed(WibTime(10, 12, 0), Wib, closed));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 12, 0), Wib, Config("{}")));

        var open = Config("""
            {
              "open_override": "open",
              "opening_hours": {"open": "10:00", "close": "22:00"},
              "closed_dates": ["2027-01-10"]
            }
            """);
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 3, 0), Wib, open));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 23, 0), Wib, open));
    }

    [Fact]
    public void MissingHoursAreOpenInAutoModeButClosedDatesStillApply()
    {
        var noHours = Config("""{"open_override":"auto"}""");
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 3, 0), Wib, noHours));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 23, 0), Wib, noHours));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 12, 0), Wib, Config("{}")));

        var closedDate = Config("""{"open_override":"auto","closed_dates":["2027-01-10"]}""");
        Assert.True(BoothSchedule.IsClosed(WibTime(10, 12, 0), Wib, closedDate));
    }

    [Fact]
    public void SameDayHoursAreOpenAtOpenAndClosedAtClose()
    {
        var config = Config("""
            {"open_override":"auto","opening_hours":{"open":"10:00","close":"22:00"}}
            """);
        Assert.True(BoothSchedule.IsClosed(WibTime(10, 9, 59), Wib, config));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 10, 0), Wib, config));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 21, 59), Wib, config));
        Assert.True(BoothSchedule.IsClosed(WibTime(10, 22, 0), Wib, config));
        Assert.True(BoothSchedule.IsClosed(WibTime(10, 22, 1), Wib, config));
    }

    [Fact]
    public void OvernightHoursWrapAcrossMidnight()
    {
        var config = Config("""
            {"open_override":"auto","opening_hours":{"open":"22:00","close":"02:00"}}
            """);
        Assert.True(BoothSchedule.IsClosed(WibTime(10, 21, 59), Wib, config));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 22, 0), Wib, config));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 23, 30), Wib, config));
        Assert.False(BoothSchedule.IsClosed(WibTime(11, 0, 0), Wib, config));
        Assert.False(BoothSchedule.IsClosed(WibTime(11, 1, 59), Wib, config));
        Assert.True(BoothSchedule.IsClosed(WibTime(11, 2, 0), Wib, config));
        Assert.True(BoothSchedule.IsClosed(WibTime(11, 2, 1), Wib, config));
    }

    [Fact]
    public void EqualOpeningAndClosingHoursMeanOpenAllDay()
    {
        var config = Config("""
            {"open_override":"auto","opening_hours":{"open":"10:00","close":"10:00"}}
            """);
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 5, 0), Wib, config));
        Assert.False(BoothSchedule.IsClosed(WibTime(10, 10, 0), Wib, config));
    }

    [Fact]
    public void ClosedDatesUseOutletLocalDateAcrossTheDateLine()
    {
        var config = Config("""{"open_override":"auto","closed_dates":["2027-01-11"]}""");
        // 2027-01-10T18:00Z is 2027-01-11 01:00 in WIB.
        var eveningUtc = new DateTimeOffset(2027, 1, 10, 18, 0, 0, TimeSpan.Zero);
        Assert.True(BoothSchedule.IsClosed(eveningUtc, Wib, config));

        var previousLocalDate = Config("""{"open_override":"auto","closed_dates":["2027-01-10"]}""");
        Assert.False(BoothSchedule.IsClosed(eveningUtc, Wib, previousLocalDate));

        // 2027-01-10T16:59:59Z is still 2027-01-10 23:59:59 in WIB.
        var justBeforeUtc = new DateTimeOffset(2027, 1, 10, 16, 59, 59, TimeSpan.Zero);
        Assert.True(BoothSchedule.IsClosed(justBeforeUtc, Wib, previousLocalDate));
        Assert.False(BoothSchedule.IsClosed(justBeforeUtc, Wib, config));
    }

    [Fact]
    public void TimezoneConversionUsesWib()
    {
        var config = Config("""
            {"open_override":"auto","opening_hours":{"open":"10:00","close":"22:00"}}
            """);
        // 10:00 WIB is 03:00 UTC.
        Assert.True(BoothSchedule.IsClosed(new DateTimeOffset(2027, 1, 10, 2, 59, 0, TimeSpan.Zero), Wib, config));
        Assert.False(BoothSchedule.IsClosed(new DateTimeOffset(2027, 1, 10, 3, 0, 0, TimeSpan.Zero), Wib, config));
        Assert.False(BoothSchedule.IsClosed(new DateTimeOffset(2027, 1, 10, 14, 59, 0, TimeSpan.Zero), Wib, config));
        Assert.True(BoothSchedule.IsClosed(new DateTimeOffset(2027, 1, 10, 15, 0, 0, TimeSpan.Zero), Wib, config));
        Assert.Equal(new TimeOnly(3, 0), BoothSchedule.LocalTime(
            new DateTimeOffset(2027, 1, 10, 20, 0, 0, TimeSpan.Zero), Wib));
    }
}

public class DriverPrecedenceTests
{
    private static BoothConfig Config(string drivers) =>
        BoothConfig.Parse($$"""{"desired_drivers":{{drivers}}}""");

    [Fact]
    public void LocalOverrideBeatsCloudDesiredBeatsSingleDiscoveredCandidate()
    {
        var config = Config("""{"camera":"canon-edsdk","printer":"spooler"}""");
        Assert.Equal("webcam-mf", DriverPrecedence.Select(DeviceRole.Camera, config, "webcam-mf",
            ["canon-edsdk", "webcam-mf"]));
        Assert.Equal("canon-edsdk", DriverPrecedence.Select(DeviceRole.Camera, config, null,
            ["canon-edsdk", "webcam-mf"]));
        Assert.Equal("canon-edsdk", DriverPrecedence.Select(DeviceRole.Camera, config, "   ",
            ["canon-edsdk"]));
        Assert.Equal("spooler", DriverPrecedence.Select(DeviceRole.Printer, config, null, []));
        Assert.Equal("sim-camera", DriverPrecedence.Select(DeviceRole.Camera, Config("{}"), null,
            ["sim-camera"]));
    }

    [Fact]
    public void AutoNeedsExactlyOneDistinctCandidateOtherwiseMissing()
    {
        Assert.Null(DriverPrecedence.Select(DeviceRole.Camera, null, null));
        Assert.Null(DriverPrecedence.Select(DeviceRole.Camera, null, null, []));
        Assert.Equal("canon-edsdk", DriverPrecedence.Select(DeviceRole.Camera, null, null,
            ["canon-edsdk", "canon-edsdk"]));
        Assert.Null(DriverPrecedence.Select(DeviceRole.Camera, null, null,
            ["canon-edsdk", "webcam-mf"]));
        Assert.Null(DriverPrecedence.Select(DeviceRole.Camera, Config("""{"camera":"  "}"""), null,
            ["canon-edsdk", "webcam-mf"]));
    }

    [Fact]
    public void RolesMapToWireKeysAndLookupIgnoresCase()
    {
        Assert.Equal("camera", DriverPrecedence.RoleKey(DeviceRole.Camera));
        Assert.Equal("trigger", DriverPrecedence.RoleKey(DeviceRole.Trigger));
        Assert.Equal("printer", DriverPrecedence.RoleKey(DeviceRole.Printer));
        Assert.Equal("payment_terminal", DriverPrecedence.RoleKey(DeviceRole.PaymentTerminal));
        Assert.Equal("scanner", DriverPrecedence.RoleKey(DeviceRole.Scanner));

        var config = Config("""{"Camera":"canon-edsdk","PRINTER":"spooler"}""");
        Assert.Equal("canon-edsdk", config.DesiredDriver(DeviceRole.Camera));
        Assert.Equal("spooler", DriverPrecedence.CloudDesired(DeviceRole.Printer, config));
        Assert.Null(DriverPrecedence.CloudDesired(DeviceRole.Trigger, config));
        Assert.Null(DriverPrecedence.CloudDesired(DeviceRole.Printer, null));
        Assert.Throws<ArgumentOutOfRangeException>(() => DriverPrecedence.RoleKey((DeviceRole)99));
    }
}
