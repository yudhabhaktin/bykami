public sealed class KioskTests : Fixture
{
    [Fact]
    public void WalkAwayOnlyBeforePayment()
    {
        var ui = new Kiosk();
        ui.Navigate(Step.Pay);
        Assert.False(ui.Tick(44999,true));
        ui.Touch();
        Assert.True(ui.Tick(45000,true));
        ui.Navigate(Step.Session);
        Assert.False(ui.Tick(50000,true));
        ui.Navigate(Step.Capture);
        ui.Count(true);
        ui.Tick(1000,true);
        ui.Tick(90000,false);
        Assert.Equal(4000, ui.Countdown);
        Assert.Equal(299000, ui.Remaining);
        ui.Tick(4000,true);
        Assert.Equal(0, ui.Countdown);
        ui.Count(false);
        Assert.Equal(3000, ui.Countdown);
        Assert.Equal(6,Kiosk.Target(2,6,15));
        Assert.Equal(15,Kiosk.Target(12,6,15));
        ui.Navigate(Step.Done);
        Assert.True(ui.Tick(12000,true));
    }

    [Fact]
    public void CaptureDeadlineAndCutSurviveNavigation()
    {
        var offer = Catalog.Embedded().Only;
        string session = Db.Start("sim", offer, new SimPayment(Time));
        Db.MarkPaid(session);
        Db.SaveCamera(session, offer.TemplateId, false, 10000);
        Time.Seconds += 4;
        Assert.Equal((offer.TemplateId, false, 6000L), Db.CameraState(session));
        Db.SaveCamera(session, offer.TemplateId, true, 6000);
        Time.Seconds += 7;
        Assert.Equal((offer.TemplateId, true, 0L), Db.CameraState(session));
    }

    [Fact]
    public void LockoutSurvivesReload()
    {
        string tech = Random.Shared.Next(100000,500000).ToString();
        string staff = Random.Shared.Next(500000,999999).ToString();
        var settings = new DeviceSettings { Local = new(PinHash.Create(tech), PinHash.Create(staff)) };
        var now = Time.GetUtcNow();
        Assert.Equal(Access.Staff,settings.Login(Root,staff,now));
        for(int i=0;i<5;i++) Assert.Equal(Access.None,settings.Login(Root,"",now));
        settings = DeviceSettings.Load(Root);
        Assert.Equal(Access.None,settings.Login(Root,tech,now.AddSeconds(299)));
        Assert.Equal(Access.Technician,settings.Login(Root,tech,now.AddMinutes(5)));
    }

    [Fact]
    public void DeviceSettingsCarriesApiBaseUrlUnderSnakeCase()
    {
        string dir = Path.Combine(Root, "settings");
        var defaults = new DeviceSettings();
        Assert.Equal("https://app.bykami.id", defaults.ApiBaseUrl);
        defaults.ApiBaseUrl = "https://booth-api.example.test";
        defaults.Save(dir);
        string json = File.ReadAllText(Path.Combine(dir, "device.json"));
        Assert.Contains("\"api_base_url\":\"https://booth-api.example.test\"", json);
        Assert.Equal("https://booth-api.example.test", DeviceSettings.Load(dir).ApiBaseUrl);

        File.WriteAllText(Path.Combine(dir, "device.json"), "{}");
        Assert.Equal("https://app.bykami.id", DeviceSettings.Load(dir).ApiBaseUrl);
    }
}
