using System.ComponentModel;
using System.Diagnostics;
using System.IO.Compression;
using System.Security.Principal;
using System.Text;
using System.Text.Json;

namespace Bykami.Booth.Setup;

internal static class Program
{
    private const string Manual = "Coba lagi atau gunakan cara manual (PowerShell) di halaman Instalasi booth.";

    public static async Task<int> Main(string[] args)
    {
        bool interactive = args.Length == 0;
        try
        {
            if (args is ["--self-test"])
            {
                SelfTest();
                Console.WriteLine("SETUP-SELFTEST-OK");
                return 0;
            }
            if (args is ["--help"])
            {
                Console.WriteLine("""
                    Pemasangan Booth by KAMI
                    Klik dua kali untuk memasang, atau gunakan opsi berikut.
                      --enroll-code, -e <kode>       8 karakter A-Z atau 2-7
                      --timezone, -t <1|2|3|ID>     WIB (1), WITA (2), WIT (3) atau ID Windows
                      --api-base-url <alamat>       https://app.bykami.id
                      --release-repo <pemilik/repo> yudhabhaktin/bykami
                      --version <versi>             Pilih versi tertentu
                      --dry-run                     Lihat rencana tanpa mengunduh berkas
                      --self-test                   Uji lokal tanpa jaringan
                      --help                        Lihat bantuan
                    """);
                return 0;
            }

            var options = SetupOptions.Parse(args);
            interactive = options.Interactive;
            if (!options.DryRun && !IsAdministrator())
            {
                if (options.NoElevate) throw new InvalidOperationException("Jalankan sebagai administrator.");
                Relaunch(args);
                return 0;
            }

            Console.WriteLine("Pemasangan Booth by KAMI");
            string? code = options.Code ?? (options.DryRun ? null : PromptCode());
            string zone = options.Zone ?? (options.DryRun ? SetupOptions.ZoneId("1") : PromptZone());
            if (interactive)
            {
                Console.WriteLine("PC akan restart otomatis. Simpan pekerjaan Anda.");
                Console.WriteLine("Tekan Enter untuk mulai memasang...");
                ReadLine();
            }

            using var client = new HttpClient { Timeout = TimeSpan.FromSeconds(60) };
            client.DefaultRequestHeaders.UserAgent.ParseAdd("Bykami-Booth-Setup/1.0");
            var release = await Release.Resolve(client, options);
            Console.WriteLine(release.Channel == "pilot"
                ? $"Belum ada rilis stabil; memakai rilis pilot {release.Version}"
                : $"Rilis {release.Channel} {release.Version}");
            if (options.DryRun)
            {
                Console.WriteLine($"Pratinjau unduhan dari {options.Repo}: {string.Join(", ", release.Assets)}");
                Console.WriteLine($"Periksa tanda tangan, pasang layanan, daftarkan booth di {options.Api}, " +
                    $"atur zona waktu {zone} dan kiosk otomatis, lalu restart.");
                return 0;
            }

            int status = await Install(client, options, release, code!, zone);
            if (status == 0) Console.WriteLine("Pemasangan selesai. PC akan restart otomatis.");
            else Fail($"Pemasangan gagal (kode keluar {status}). Periksa pesan di atas.", interactive);
            return status;
        }
        catch (Exception ex) when (ex is HttpRequestException or OperationCanceledException or
            JsonException or KeyNotFoundException or FormatException or InvalidDataException)
        {
            Fail($"Gagal mengambil atau membaca rilis. {ex.Message}\n{Manual}", interactive);
        }
        catch (Exception ex)
        {
            Fail($"Pemasangan gagal. {ex.Message}\n{Manual}", interactive);
        }
        return 1;
    }

    private static bool IsAdministrator()
    {
        if (!OperatingSystem.IsWindows()) throw new PlatformNotSupportedException("Gunakan Windows 11 Pro x64.");
        using var identity = WindowsIdentity.GetCurrent();
        return new WindowsPrincipal(identity).IsInRole(WindowsBuiltInRole.Administrator);
    }

    private static void Relaunch(string[] args)
    {
        var start = new ProcessStartInfo(Environment.ProcessPath!)
        {
            UseShellExecute = true, Verb = "runas"
        };
        foreach (string arg in args) start.ArgumentList.Add(arg);
        start.ArgumentList.Add("--no-elevate");
        try
        {
            using var elevated = Process.Start(start) ?? throw new InvalidOperationException("Gagal membuka Setup.");
        }
        catch (Win32Exception ex) when (ex.NativeErrorCode == 1223)
        {
            throw new InvalidOperationException("Izin administrator (UAC) dibatalkan. Buka kembali Setup dan pilih Ya.");
        }
    }

    private static string ReadLine() => Console.ReadLine() ?? throw new EndOfStreamException("Masukan terhenti.");

    private static string PromptCode()
    {
        while (true)
        {
            Console.Write("Kode pendaftaran (8 karakter): ");
            string value;
            if (Console.IsInputRedirected) value = ReadLine();
            else
            {
                var input = new StringBuilder();
                while (true)
                {
                    var key = Console.ReadKey(intercept: true);
                    if (key.Key == ConsoleKey.Enter) break;
                    if (key.Key == ConsoleKey.Backspace && input.Length > 0)
                    {
                        input.Length--;
                        Console.Write("\b \b");
                    }
                    else if (!char.IsControl(key.KeyChar))
                    {
                        input.Append(key.KeyChar);
                        Console.Write('*');
                    }
                }
                Console.WriteLine();
                value = input.ToString();
            }
            try { return SetupOptions.ValidateCode(value); }
            catch (ArgumentException ex) { Console.WriteLine(ex.Message); }
        }
    }

    private static string PromptZone()
    {
        while (true)
        {
            Console.Write("Zona waktu [1] WIB  [2] WITA  [3] WIT (Enter = 1): ");
            string value = ReadLine().Trim();
            if (value is "" or "1" or "2" or "3") return SetupOptions.ZoneId(value == "" ? "1" : value);
            Console.WriteLine("Pilih 1, 2 atau 3.");
        }
    }

    private static void Fail(string message, bool interactive)
    {
        Console.Error.WriteLine(message);
        if (interactive)
        {
            Console.WriteLine("Tekan Enter untuk keluar.");
            Console.ReadLine();
        }
    }

    private static async Task<int> Install(HttpClient client, SetupOptions options, Release release, string code, string zone)
    {
        // Run elevated scripts only from a fresh directory under an administrator-controlled parent.
        string root = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles);
        string temp = Directory.CreateDirectory(Path.Combine(root, $"Bykami-Setup-{Guid.NewGuid():N}")).FullName;
        try
        {
            await release.Download(client, options.Repo, temp);
            string installer = Path.Combine(temp, "installer");
            ZipFile.ExtractToDirectory(Path.Combine(temp, release.Stem + "-installer.zip"), installer);
            var start = new ProcessStartInfo(Path.Combine(Environment.SystemDirectory, @"WindowsPowerShell\v1.0\powershell.exe"))
            {
                WorkingDirectory = installer,
                UseShellExecute = false,
                ArgumentList =
                {
                    "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", Path.Combine(installer, "install-booth.ps1"),
                    "-ReleaseDir", temp, "-Version", release.Version, "-EnrollCode", code, "-TimeZone", zone,
                    "-KioskUser", "Auto", "-ApiBaseUrl", options.Api
                }
            };
            Console.WriteLine("Memeriksa tanda tangan dan memasang booth...");
            using var process = Process.Start(start) ?? throw new InvalidOperationException("Gagal membuka PowerShell.");
            await process.WaitForExitAsync();
            return process.ExitCode;
        }
        finally
        {
            try { Directory.Delete(temp, recursive: true); }
            catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
            {
                Console.Error.WriteLine($"Folder sementara belum terhapus: {temp}");
            }
        }
    }

    private static void SelfTest()
    {
        var options = SetupOptions.Parse(["-e", " k7m2p4qx ", "-t", "1", "--version", "1.0.36",
            "--api-base-url", "https://example.org/", "--release-repo", "test/booth", "--dry-run", "--no-elevate"]);
        if (options.Code != "K7M2P4QX" || options.Zone != "SE Asia Standard Time" ||
            options.Api != "https://example.org" || options.Version != "1.0.36" || options.Repo != "test/booth" ||
            !options.DryRun || !options.NoElevate || SetupOptions.ZoneId("2") != "Singapore Standard Time" ||
            SetupOptions.ZoneId("3") != "Tokyo Standard Time" ||
            SetupOptions.Parse(["--timezone", "UTC", "--enroll-code", "ABCDEFG2"]).Interactive)
            throw new InvalidOperationException("Uji opsi gagal.");

        string[][] invalid = [["-e", "AAAAAAA1"], ["-e", "ABC"], ["-e", "ABCDEFGHI"], ["--timezone", "4"],
            ["--version", "1.0.2/"], ["--api-base-url", "http://example.org"], ["--release-repo", "../a"], ["-t"]];
        foreach (var args in invalid)
        {
            try { SetupOptions.Parse(args); }
            catch (ArgumentException) { continue; }
            throw new InvalidOperationException("Opsi tidak valid diterima.");
        }

        using var list = JsonDocument.Parse("""
            [{"tag_name":"agent-2"},{"tag_name":"booth-v1.0.38","draft":true},
             {"tag_name":"booth-v1.0.37","draft":false,"prerelease":true},
             {"tag_name":"booth-v1.0.35","draft":false,"prerelease":false,"published_at":"2026-12-18T00:00:00Z"},
             {"tag_name":"booth-v1.0.36","draft":false,"prerelease":false,"published_at":"2026-12-19T00:00:00Z"}]
            """);
        if (Release.PilotVersion(list.RootElement) != "1.0.36") throw new InvalidOperationException("Uji pilot gagal.");
    }
}
