using System.Net;
using System.Text.Json;

namespace Bykami.Booth.Setup;

internal sealed record Release(string Version, string Channel)
{
    public string Stem => $"bykami-booth-{Version}";
    public string[] Assets => [$"{Stem}-installer.zip", $"{Stem}-win-x64.zip",
        $"{Stem}.manifest.json", $"{Stem}.manifest.sig"];

    public static bool ValidVersion(string value) =>
        System.Version.TryParse(value, out var parsed) && parsed.Build >= 0 &&
        parsed.Revision == -1 && parsed.ToString() == value;

    public static string PilotVersion(JsonElement releases)
    {
        string? latest = null;
        DateTimeOffset newest = DateTimeOffset.MinValue;
        const string prefix = "booth-v";
        foreach (var item in releases.EnumerateArray())
        {
            string? tag = item.GetProperty("tag_name").GetString();
            if (tag == null || !tag.StartsWith(prefix, StringComparison.Ordinal) ||
                !ValidVersion(tag[prefix.Length..]) || item.GetProperty("draft").GetBoolean() ||
                item.GetProperty("prerelease").GetBoolean()) continue;

            var date = item.GetProperty("published_at").GetDateTimeOffset();
            if (date > newest)
            {
                latest = tag[prefix.Length..];
                newest = date;
            }
        }
        return latest ?? throw new InvalidDataException("Belum ada rilis booth di GitHub.");
    }

    public static async Task<Release> Resolve(HttpClient client, SetupOptions options)
    {
        if (options.Version != null) return new(options.Version, "pilihan");
        using var response = await client.GetAsync($"{options.Api}/v1/booth/releases/stable");
        if (response.StatusCode == HttpStatusCode.NotFound)
        {
            using var list = JsonDocument.Parse(await client.GetByteArrayAsync(
                $"https://api.github.com/repos/{options.Repo}/releases?per_page=30"));
            return new(PilotVersion(list.RootElement), "pilot");
        }

        response.EnsureSuccessStatusCode();
        // The script reads the signed manifest and signature from ReleaseDir.
        using var offer = JsonDocument.Parse(await response.Content.ReadAsStreamAsync());
        string? version = offer.RootElement.GetProperty("version").GetString();
        if (response.StatusCode != HttpStatusCode.OK || version == null || !ValidVersion(version))
            throw new InvalidDataException("Versi rilis stabil tidak valid.");
        return new(version, "stabil");
    }

    public async Task Download(HttpClient client, string repo, string directory)
    {
        string url = $"https://github.com/{repo}/releases/download/booth-v{Version}/";
        Console.WriteLine($"Mengunduh rilis {Channel} {Version}...");
        foreach (string name in Assets)
        {
            for (int attempt = 1; ; attempt++)
            {
                try
                {
                    Console.Write($"  {name} ... ");
                    using var timeout = new CancellationTokenSource(TimeSpan.FromMinutes(10));
                    using var response = await client.GetAsync(url + name, HttpCompletionOption.ResponseHeadersRead, timeout.Token);
                    response.EnsureSuccessStatusCode();
                    await using var file = File.Create(Path.Combine(directory, name));
                    await response.Content.CopyToAsync(file, timeout.Token);
                    if (file.Length == 0) throw new IOException("Berkas kosong.");
                    Console.WriteLine($"{file.Length:N0} byte");
                    break;
                }
                catch (Exception ex) when (attempt < 3 && ex is HttpRequestException or IOException or OperationCanceledException)
                {
                    Console.WriteLine("Gagal, mencoba lagi...");
                    await Task.Delay(TimeSpan.FromSeconds(attempt));
                }
            }
        }
    }
}
