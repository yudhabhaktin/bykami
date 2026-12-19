using System.Text.Json;
using System.Text.RegularExpressions;

public class CompatibilityTests : Domain
{
    [Fact]
    public void CatalogMatchesFrozenGoAndMarketing()
    {
        DirectoryInfo? repo = new(AppContext.BaseDirectory);
        while (repo != null && !File.Exists(Path.Combine(repo.FullName, "agent/internal/catalog/packages.json")))
            repo = repo.Parent;
        Assert.NotNull(repo);
        var packages = JsonSerializer.Deserialize<Package[]>(
            File.ReadAllText(Path.Combine(repo.FullName, "agent/internal/catalog/packages.json")),
            new JsonSerializerOptions { PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower });
        Assert.NotNull(packages);
        var offer = new Catalog(packages).Only;
        Assert.Equal(Mini, offer);
        // Studio moved its inline MINI offering into the published self-photo catalog.
        string catalog = Path.Combine(repo.FullName, "packages/content/src/catalog/studio.json");
        if (File.Exists(catalog))
        {
            using var document = JsonDocument.Parse(File.ReadAllText(catalog));
            var service = Assert.Single(document.RootElement.GetProperty("services").EnumerateArray(),
                item => item.GetProperty("package_id").GetString() == $"self-{offer.Id}");
            Assert.Equal(offer.PriceIdr, service.GetProperty("price_idr").GetInt32());
            Assert.Equal(offer.DurationMinutes, service.GetProperty("duration_minutes").GetInt32());
            return;
        }
        var studio = File.ReadAllText(Path.Combine(repo.FullName, "packages/content/src/verticals/studio.ts"));
        var block = studio.Split($"id: \"{offer.Id}\"")[1].Split("id:")[0];
        int Value(string key) => int.Parse(Regex.Match(block, key + @":\s*(?:un)?verified\(([\d_]+),")
            .Groups[1].Value.Replace("_", ""));
        Assert.Equal(offer.PriceIdr, Value("priceIDR"));
        Assert.Equal(offer.DurationMinutes, Value("durationMinutes"));
    }

    [Fact]
    public void ConsentRequiredAndMarketingDefaultsOff()
    {
        var id = Start();
        Assert.Throws<ArgumentException>(() => Db.RecordDelivery(id, "dummy", ""));
        Db.RecordDelivery(id, "dummy", "kiosk-consent-2026-07");
        Assert.Equal(0, Db.Number("SELECT marketing_consent FROM sessions"));
        Db.RecordDelivery(id, "dummy", "kiosk-consent-2026-07", true);
        Assert.Equal(1, Db.Number("SELECT marketing_consent FROM sessions"));
        Assert.Equal(Time.Seconds, Db.Number("SELECT consented_at FROM sessions"));
    }

    [Fact]
    public void RestartPreservesTicketsAndReleasesUnticketedCopies()
    {
        Assert.Equal(100, PrintSpec.For(Layout.Strip2x6).Sheets(200));
        Db.LoadRoll();
        var id = Start(copies: 2);
        var job = new PrintRequest("sheets/file.jpg", Layout.FourR, 1, false);
        var first = Db.Submit(id, job);
        Db.Submit(id, job);
        Db.Attach(Db.Claim()!, new("standard", 12));
        Db.Claim();
        Db.Dispose();
        using var reopened = Store.Open(PathOf("booth.db"));
        var ticket = Assert.Single(reopened.RecoverPrints());
        Assert.Equal(first, ticket.Key);
        Assert.Equal(12, ticket.Value.JobId);
        Assert.Equal(1, reopened.CopiesForSession(id));
        Assert.Equal(700, reopened.Remaining);
    }
}
