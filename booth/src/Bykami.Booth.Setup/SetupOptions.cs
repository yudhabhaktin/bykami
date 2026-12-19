using System.Text.RegularExpressions;

namespace Bykami.Booth.Setup;

internal sealed class SetupOptions
{
    public string? Code { get; private set; }
    public string? Zone { get; private set; }
    public string? Version { get; private set; }
    public string Api { get; private set; } = "https://app.bykami.id";
    public string Repo { get; private set; } = "yudhabhaktin/bykami";
    public bool DryRun { get; private set; }
    public bool NoElevate { get; private set; }
    public bool Interactive => !DryRun && (Code == null || Zone == null);

    public static string ValidateCode(string input)
    {
        string code = input.Trim().ToUpperInvariant();
        return Regex.IsMatch(code, @"\A[A-Z2-7]{8}\z") ? code
            : throw new ArgumentException("Gunakan 8 karakter A-Z atau 2-7.");
    }

    public static string ZoneId(string input) => input.Trim() switch
    {
        "1" => "SE Asia Standard Time",
        "2" => "Singapore Standard Time",
        "3" => "Tokyo Standard Time",
        var id when !id.Contains('/') && TimeZoneInfo.TryFindSystemTimeZoneById(id, out _) => id,
        _ => throw new ArgumentException("Pilih zona waktu 1, 2, 3 atau ID zona waktu Windows.")
    };

    public static SetupOptions Parse(string[] args)
    {
        var options = new SetupOptions();
        for (int i = 0; i < args.Length; i++)
        {
            string flag = args[i];
            string Value()
            {
                if (++i >= args.Length || args[i].StartsWith('-') || string.IsNullOrWhiteSpace(args[i]))
                    throw new ArgumentException($"Nilai {flag} wajib diisi.");
                return args[i];
            }

            switch (flag)
            {
                case "--enroll-code" or "-e": options.Code = ValidateCode(Value()); break;
                case "--timezone" or "-t": options.Zone = ZoneId(Value()); break;
                case "--version":
                    options.Version = Value();
                    if (!Release.ValidVersion(options.Version))
                        throw new ArgumentException("Versi harus berupa tiga angka, misalnya 1.0.36.");
                    break;
                case "--api-base-url":
                    options.Api = Value().TrimEnd('/');
                    if (!Uri.TryCreate(options.Api, UriKind.Absolute, out var uri) || uri.Scheme != "https"
                        || uri.UserInfo != "" || uri.GetLeftPart(UriPartial.Authority) != options.Api)
                        throw new ArgumentException("Gunakan alamat API HTTPS tanpa jalur.");
                    break;
                case "--release-repo":
                    options.Repo = Value();
                    if (!Regex.IsMatch(options.Repo, @"\A[a-zA-Z0-9-]+/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*\z"))
                        throw new ArgumentException("Gunakan format pemilik/repositori untuk GitHub.");
                    break;
                case "--dry-run": options.DryRun = true; break;
                case "--no-elevate": options.NoElevate = true; break;
                default: throw new ArgumentException("Opsi tidak dikenal. Lihat --help.");
            }
        }
        return options;
    }
}
