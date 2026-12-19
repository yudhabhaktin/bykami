using System.Text.Json;
using Bykami.Booth.Core.Cloud;

public class BoothConfigTests
{
    private const string FullDocument = """
        {
          "version": 42,
          "outlet": {
            "id": "out_1",
            "code": "jajag",
            "name": "Jajag #1",
            "address": "Jl. Jajag",
            "timezone": "Asia/Jakarta",
            "latitude": -7.8,
            "longitude": 110.4,
            "active": true
          },
          "placement": "lantai 1",
          "opening_hours": {"open": "10:00", "close": "22:00"},
          "closed_dates": ["2027-01-01", "2027-01-11"],
          "open_override": "auto",
          "catalog": {
            "packages": [
              {
                "id": "mini",
                "name": "Paket Mini",
                "price_idr": 50000,
                "duration_minutes": 7,
                "take_limit": 20,
                "template_id": "gacoan-2-pos-udara",
                "print_copies": 2
              },
              {"id": "standard", "price_idr": 60000}
            ]
          },
          "update_window": {"start": "22:30", "end": "09:30"},
          "features": {"digital_delivery": true, "clips": false, "payment_mode": "cashier"},
          "texts": {"welcome": "Halo", "footer": "Terima kasih"},
          "desired_drivers": {"camera": "canon-edsdk", "printer": "spooler"},
          "consent_version": "kiosk-consent-2026-07",
          "heartbeat_interval_s": 45,
          "retention_days": 30,
          "staff_pin_hash": "pbkdf2-sha256$600000$c2FsdHNhbHRzYWx0c2FsdA==$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g=",
          "technician_pin_hash": ""
        }
        """;

    [Fact]
    public void ParsesFullResolvedDocument()
    {
        var config = BoothConfig.Parse(FullDocument);
        Assert.Equal(42, config.Version);
        Assert.NotNull(config.Outlet);
        Assert.Equal("out_1", config.Outlet!.Id);
        Assert.Equal("jajag", config.Outlet.Code);
        Assert.Equal("Jajag #1", config.Outlet.Name);
        Assert.Equal("Jl. Jajag", config.Outlet.Address);
        Assert.Equal("Asia/Jakarta", config.Outlet.Timezone);
        Assert.Equal(-7.8, config.Outlet.Latitude);
        Assert.Equal(110.4, config.Outlet.Longitude);
        Assert.True(config.Outlet.Active);
        Assert.Equal("lantai 1", config.Placement);
        Assert.Equal(new OpeningHours(new(10, 0), new(22, 0)), config.OpeningHours);
        Assert.Equal(new[] { new DateOnly(2027, 1, 1), new DateOnly(2027, 1, 11) }, config.ClosedDates);
        Assert.Equal(OpenOverride.Auto, config.OpenOverride);
        Assert.NotNull(config.Catalog);
        Assert.Equal(2, config.Catalog!.Packages.Count);
        var first = config.Catalog.Packages[0];
        Assert.Equal(new BoothCatalogPackage("mini", "Paket Mini", 50000, 7, 20,
            "gacoan-2-pos-udara", 2), first);
        var second = config.Catalog.Packages[1];
        Assert.Equal(new BoothCatalogPackage("standard", null, 60000, null, null, null, null), second);
        Assert.Equal(new UpdateWindow(new(22, 30), new(9, 30)), config.UpdateWindow);
        Assert.Equal(new BoothFeatures(true, false, "cashier"), config.Features);
        Assert.Equal("Halo", config.Texts["welcome"]);
        Assert.Equal("Terima kasih", config.Texts["footer"]);
        Assert.Equal(2, config.Texts.Count);
        Assert.Equal("canon-edsdk", config.DesiredDrivers["camera"]);
        Assert.Equal("spooler", config.DesiredDrivers["printer"]);
        Assert.Equal("kiosk-consent-2026-07", config.ConsentVersion);
        Assert.Equal(45, config.HeartbeatIntervalS);
        Assert.Equal(30, config.RetentionDays);
        Assert.Equal("pbkdf2-sha256$600000$c2FsdHNhbHRzYWx0c2FsdA==$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g=",
            config.StaffPinHash);
        Assert.Equal("", config.TechnicianPinHash);
    }

    [Fact]
    public void MinimalDocumentUsesDocumentedDefaults()
    {
        var config = BoothConfig.Parse("{}");
        Assert.Equal(0, config.Version);
        Assert.Null(config.Outlet);
        Assert.Equal("", config.Placement);
        Assert.Null(config.Catalog);
        Assert.Null(config.OpeningHours);
        Assert.Empty(config.ClosedDates);
        Assert.Equal(OpenOverride.Auto, config.OpenOverride);
        Assert.Null(config.UpdateWindow);
        Assert.Equal(new BoothFeatures(false, true, "cashier"), config.Features);
        Assert.Empty(config.Texts);
        Assert.Empty(config.DesiredDrivers);
        Assert.Equal("1", config.ConsentVersion);
        Assert.Equal(30, config.HeartbeatIntervalS);
        Assert.Equal(7, config.RetentionDays);
        Assert.Equal("", config.StaffPinHash);
        Assert.Equal("", config.TechnicianPinHash);
    }

    [Fact]
    public void EmptySectionsAreToleratedAndUnknownKeysIgnored()
    {
        var config = BoothConfig.Parse("""
            {
              "version": 7,
              "outlet": {"id": "o", "code": "c", "timezone": "Asia/Jakarta"},
              "opening_hours": {},
              "update_window": null,
              "catalog": {},
              "closed_dates": [],
              "features": {},
              "texts": {},
              "desired_drivers": {},
              "future_section": {"anything": true}
            }
            """);
        Assert.Equal(7, config.Version);
        Assert.NotNull(config.Outlet);
        Assert.Null(config.Outlet!.Name);
        Assert.Null(config.Outlet.Address);
        Assert.Null(config.Outlet.Latitude);
        Assert.Null(config.Outlet.Longitude);
        Assert.True(config.Outlet.Active);
        Assert.Null(config.OpeningHours);
        Assert.Null(config.UpdateWindow);
        Assert.NotNull(config.Catalog);
        Assert.Empty(config.Catalog!.Packages);
        Assert.Empty(config.ClosedDates);
        Assert.Equal(BoothFeatures.Default, config.Features);
        Assert.Empty(config.Texts);
        Assert.Empty(config.DesiredDrivers);
    }

    public static IEnumerable<object[]> MalformedDocuments()
    {
        string[] documents =
        [
            "",
            "   ",
            "{",
            "[]",
            "null",
            """{"version":"1"}""",
            """{"version":-1}""",
            """{"placement":1}""",
            """{"outlet":[]}""",
            """{"outlet":{"id":1}}""",
            """{"outlet":{"active":"yes"}}""",
            """{"outlet":{"latitude":"south"}}""",
            """{"opening_hours":{"open":"9:00","close":"22:00"}}""",
            """{"opening_hours":{"open":"24:00","close":"22:00"}}""",
            """{"opening_hours":{"open":"10:00","close":"22:60"}}""",
            """{"opening_hours":{"open":"10:00"}}""",
            """{"update_window":{"start":"22:30"}}""",
            """{"update_window":{"start":"22:30","end":"09:30:00"}}""",
            """{"closed_dates":"2027-01-01"}""",
            """{"closed_dates":["2027-1-1"]}""",
            """{"closed_dates":[20270101]}""",
            """{"open_override":"maybe"}""",
            """{"open_override":1}""",
            """{"features":[]}""",
            """{"features":{"clips":"yes"}}""",
            """{"features":{"payment_mode":1}}""",
            """{"features":{"payment_mode":""}}""",
            """{"texts":[]}""",
            """{"texts":{"welcome":5}}""",
            """{"texts":{"":"empty key"}}""",
            """{"desired_drivers":[]}""",
            """{"desired_drivers":{"camera":1}}""",
            """{"catalog":{"packages":{}}}""",
            """{"catalog":{"packages":[{}]}}""",
            """{"catalog":{"packages":[{"id":"a","price_idr":-1}]}}""",
            """{"catalog":{"packages":[{"id":"a","price_idr":0},{"id":"a","price_idr":1}]}}""",
            """{"catalog":{"packages":[{"id":"a","price_idr":1.5}]}}""",
            """{"heartbeat_interval_s":9}""",
            """{"heartbeat_interval_s":61}""",
            """{"heartbeat_interval_s":"30"}""",
            """{"retention_days":0}""",
            """{"retention_days":366}""",
            """{"staff_pin_hash":true}""",
            """{"technician_pin_hash":[]}"""
        ];
        return documents.Select(document => new object[] { document });
    }

    [Theory]
    [MemberData(nameof(MalformedDocuments))]
    public void MalformedDocumentThrowsTypedError(string json)
    {
        Assert.Throws<BoothConfigException>(() => BoothConfig.Parse(json));
    }

    [Fact]
    public void InvalidJsonKeepsJsonExceptionAsInner()
    {
        var error = Assert.Throws<BoothConfigException>(() => BoothConfig.Parse("{"));
        Assert.IsAssignableFrom<JsonException>(error.InnerException);
        Assert.Throws<BoothConfigException>(() => BoothConfig.Parse("not json"));
    }

    [Fact]
    public void OfferDefaultsToBuiltInWithoutCatalog()
    {
        var builtin = Catalog.Embedded().Only;
        var offer = BoothConfig.Parse("{}").ResolveOffer(builtin);
        Assert.Equal(builtin, offer.Package);
        Assert.Null(offer.CloudPackageId);
        Assert.False(offer.FromCloud);

        var empty = BoothConfig.Parse("""{"catalog":{"packages":[]}}""").ResolveOffer(builtin);
        Assert.Equal(builtin, empty.Package);
        Assert.Null(empty.CloudPackageId);
    }

    [Fact]
    public void OfferOverlaysSeedPackageOnBuiltIn()
    {
        var builtin = Catalog.Embedded().Only;
        var config = BoothConfig.Parse("""{"catalog":{"packages":[{"id":"standard","price_idr":0}]}}""");
        var offer = config.ResolveOffer(Catalog.Embedded());
        Assert.Equal("standard", offer.CloudPackageId);
        Assert.True(offer.FromCloud);
        Assert.Equal(new Package("standard", builtin.Name, 0, builtin.DurationMinutes,
            builtin.TakeLimit, builtin.TemplateId, builtin.PrintCopies), offer.Package);
    }

    [Fact]
    public void OfferPrefersBuiltInIdOverFirstPackage()
    {
        var builtin = Catalog.Embedded().Only;
        var config = BoothConfig.Parse("""
            {
              "catalog": {
                "packages": [
                  {"id": "other", "name": "Other", "price_idr": 10000},
                  {"id": "mini", "name": "Mini Cloud", "price_idr": 55000}
                ]
              }
            }
            """);
        var offer = config.ResolveOffer(builtin);
        Assert.Equal("mini", offer.Package.Id);
        Assert.Equal("Mini Cloud", offer.Package.Name);
        Assert.Equal(55000, offer.Package.PriceIdr);
        Assert.Equal(builtin.DurationMinutes, offer.Package.DurationMinutes);
        Assert.Equal(builtin.TakeLimit, offer.Package.TakeLimit);
        Assert.Equal(builtin.TemplateId, offer.Package.TemplateId);
        Assert.Equal(builtin.PrintCopies, offer.Package.PrintCopies);
        Assert.Equal("mini", offer.CloudPackageId);
    }

    [Fact]
    public void OfferOverlaysEveryPresentFieldAndFallsBackToFirst()
    {
        var builtin = Catalog.Embedded().Only;
        var config = BoothConfig.Parse("""
            {
              "catalog": {
                "packages": [
                  {
                    "id": "promo",
                    "name": "Promo",
                    "price_idr": 60000,
                    "duration_minutes": 8,
                    "take_limit": 20,
                    "template_id": "gacoan-2-pos-udara",
                    "print_copies": 2
                  }
                ]
              }
            }
            """);
        var offer = config.ResolveOffer(builtin);
        Assert.Equal(new Package("promo", "Promo", 60000, 8, 20, "gacoan-2-pos-udara", 2), offer.Package);
        Assert.Equal("promo", offer.CloudPackageId);

        var partial = BoothConfig.Parse("""
            {"catalog":{"packages":[{"id":"custom","price_idr":47000,"take_limit":12}]}}
            """).ResolveOffer(builtin);
        Assert.Equal("custom", partial.Package.Id);
        Assert.Equal(builtin.Name, partial.Package.Name);
        Assert.Equal(47000, partial.Package.PriceIdr);
        Assert.Equal(builtin.DurationMinutes, partial.Package.DurationMinutes);
        Assert.Equal(12, partial.Package.TakeLimit);
        Assert.Equal(builtin.TemplateId, partial.Package.TemplateId);
        Assert.Equal(builtin.PrintCopies, partial.Package.PrintCopies);
    }

    [Fact]
    public void UpdateWindowBoundariesCrossingMidnightAndSameDay()
    {
        var night = new UpdateWindow(new(22, 30), new(9, 30));
        Assert.False(night.Contains(new(22, 29)));
        Assert.True(night.Contains(new(22, 30)));
        Assert.True(night.Contains(new(23, 59)));
        Assert.True(night.Contains(new(0, 0)));
        Assert.True(night.Contains(new(9, 29)));
        Assert.True(night.Contains(new TimeOnly(9, 29, 59)));
        Assert.False(night.Contains(new(9, 30)));
        Assert.False(night.Contains(new(9, 31)));
        Assert.False(night.Contains(new(12, 0)));

        var day = new UpdateWindow(new(10, 0), new(12, 0));
        Assert.False(day.Contains(new(9, 59)));
        Assert.True(day.Contains(new(10, 0)));
        Assert.True(day.Contains(new(11, 59)));
        Assert.False(day.Contains(new(12, 0)));
        Assert.False(day.Contains(new(12, 1)));

        var equal = new UpdateWindow(new(10, 0), new(10, 0));
        Assert.False(equal.Contains(new(10, 0)));
        Assert.False(equal.Contains(new(9, 0)));
    }

    [Fact]
    public void UpdateWindowHelperReadsParsedConfigAndDefaultsToNoWindow()
    {
        var config = BoothConfig.Parse("""{"update_window":{"start":"22:30","end":"09:30"}}""");
        Assert.NotNull(config.UpdateWindow);
        Assert.True(config.IsInUpdateWindow(new TimeOnly(23, 0)));
        Assert.True(config.IsInUpdateWindow(new TimeOnly(9, 0)));
        Assert.False(config.IsInUpdateWindow(new TimeOnly(9, 30)));
        Assert.False(config.IsInUpdateWindow(new TimeOnly(12, 0)));
        Assert.False(BoothConfig.Parse("{}").IsInUpdateWindow(new TimeOnly(23, 0)));
    }
}
