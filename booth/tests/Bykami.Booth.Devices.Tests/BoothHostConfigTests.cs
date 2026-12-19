using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Core.Protocol;
using Xunit;

namespace Bykami.Booth.Devices.Tests;

public sealed class BoothHostConfigTests : IDisposable
{
    private readonly string root = Directory.CreateTempSubdirectory().FullName;

    public void Dispose()
    {
        try { Directory.Delete(root, true); }
        catch (IOException) { }
    }

    [Fact]
    public async Task AppliedConfigDrivesOfferScheduleFeaturesAndStatus()
    {
        await using var flow = await App.SimFlow.OpenAsync(root, false, (_, _) => Task.FromResult(false));
        Assert.False(flow.Configured);
        Assert.Equal(0, flow.AppliedConfigVersion);
        await Assert.ThrowsAsync<InvalidOperationException>(() => flow.Buy());

        var config = BoothConfig.Parse("""
            {
              "version": 7,
              "outlet": {"id":"out_1","code":"jajag","name":"Jajag #1","timezone":"Asia/Jakarta","active":true},
              "opening_hours": {"open":"10:00","close":"22:00"},
              "closed_dates": ["2027-01-11"],
              "open_override": "auto",
              "features": {"digital_delivery": true, "clips": false, "payment_mode": "cashier"},
              "texts": {"welcome":"Halo"},
              "consent_version": "consent-2",
              "retention_days": 14,
              "desired_drivers": {},
              "catalog": {"packages":[{"id":"special","name":"Paket Spesial","price_idr":55000,
                "duration_minutes":7,"take_limit":10,"template_id":"gacoan-2-pos-udara","print_copies":2}]}
            }
            """);
        await flow.ApplyConfigAsync(config, TestContext.Current.CancellationToken);
        Assert.True(flow.Configured);
        Assert.Equal(7, flow.AppliedConfigVersion);
        Assert.Equal("Paket Spesial", flow.Offer.Name);
        Assert.Equal(55000, flow.Offer.PriceIdr);
        Assert.Equal(7, flow.Offer.DurationMinutes);
        Assert.Equal(10, flow.Offer.TakeLimit);
        Assert.Equal(2, flow.Offer.PrintCopies);
        Assert.Equal("gacoan-2-pos-udara", flow.Offer.TemplateId);
        Assert.Equal("consent-2", flow.ConsentVersion);
        Assert.Equal(14, flow.RetentionDays);
        Assert.True(flow.Features.DigitalDelivery);
        Assert.False(flow.Features.Clips);
        Assert.Equal("Halo", flow.Texts["welcome"]);
        Assert.NotNull(flow.CloudPins);
        Assert.Null(flow.CloudPins!.Technician);
        Assert.Null(flow.CloudPins.Staff);

        var closedAt = new DateTimeOffset(2027, 1, 10, 16, 0, 0, TimeSpan.Zero); // 23:00 WIB
        var openAt = new DateTimeOffset(2027, 1, 10, 5, 0, 0, TimeSpan.Zero);   // 12:00 WIB
        Assert.True(flow.IsClosedNow(closedAt));
        Assert.False(flow.IsClosedNow(openAt));
        Assert.True(flow.IsClosedNow(new DateTimeOffset(2027, 1, 11, 5, 0, 0, TimeSpan.Zero)));
        var closedSnapshot = flow.CreateStatusSnapshot(closedAt);
        Assert.True(closedSnapshot.Closed);
        Assert.Equal(7, closedSnapshot.ConfigVersion);
        Assert.Equal(BoothState.Closed, new BoothStatusComposer().Compose(closedSnapshot).State);
        Assert.False(flow.CreateStatusSnapshot(openAt).Closed);

        flow.Settings.Closed = true; // local temporary close remains separate
        Assert.True(flow.IsClosedNow(openAt));
    }

    [Fact]
    public async Task CloudDesiredPrinterAppliesUnlessLocalOverrideWins()
    {
        await using var flow = await App.SimFlow.OpenAsync(root, false, (_, _) => Task.FromResult(false));
        await flow.ApplyConfigAsync(BoothConfig.Parse("""{"version":2,"desired_drivers":{"printer":"spooler"}}"""),
            TestContext.Current.CancellationToken);
        Assert.NotNull(flow.Printer);
        Assert.Equal("spooler", flow.Printer!.Descriptor.DriverId);
        var printer = flow.CreateStatusSnapshot(DateTimeOffset.UtcNow).Devices.Single(d => d.Role == DeviceRole.Printer);
        Assert.Equal("spooler", printer.Driver);
        Assert.False(printer.LocalOverride);

        flow.Settings.Printer = "off";
        await flow.ApplyConfigAsync(BoothConfig.Parse("""{"version":3,"desired_drivers":{"printer":"spooler"}}"""),
            TestContext.Current.CancellationToken);
        Assert.Null(flow.Printer);
        var off = flow.CreateStatusSnapshot(DateTimeOffset.UtcNow).Devices.Single(d => d.Role == DeviceRole.Printer);
        Assert.Equal("none", off.Driver);
        Assert.True(off.LocalOverride);
    }
}
