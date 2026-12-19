using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Bykami.Booth.Core;

namespace Bykami.Booth.Sign;

internal static class ReleaseManifest
{
    public const string SigningPrefix = "bykami-booth-manifest-v1\n";

    private static readonly JsonSerializerOptions JsonOptions = new()
    {
        PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower,
        WriteIndented = true
    };

    public static Version ParseVersion(string value, string optionName)
    {
        if (!Version.TryParse(value, out var version) || version.Build < 0 || version.Revision >= 0 || version.ToString() != value)
            throw new InvalidDataException($"--{optionName} must be strict major.minor.patch, got '{value}'");
        return version;
    }

    public static string[] DiscoverMigrations()
    {
        foreach (var start in CandidateStarts())
        {
            for (var dir = new DirectoryInfo(start); dir is not null; dir = dir.Parent)
            {
                var atRepoRoot = Path.Combine(dir.FullName, "booth", "src", "Bykami.Booth.Core", "Migrations");
                if (Directory.Exists(atRepoRoot))
                    return ReadMigrations(atRepoRoot);
                var insideBooth = Path.Combine(dir.FullName, "src", "Bykami.Booth.Core", "Migrations");
                if (Directory.Exists(insideBooth))
                    return ReadMigrations(insideBooth);
                var underTools = Path.Combine(dir.FullName, "Bykami.Booth.Core", "Migrations");
                if (Directory.Exists(underTools))
                    return ReadMigrations(underTools);
            }
        }
        throw new DirectoryNotFoundException("could not locate src/Bykami.Booth.Core/Migrations; run from the booth repository");
    }

    public static byte[] Build(string version, string commit, string zipPath, string launcherPath,
        string minSecureVersion, string[] migrations, DateTimeOffset createdAt)
    {
        var parsedVersion = ParseVersion(version, "version");
        var parsedMinSecure = ParseVersion(minSecureVersion, "min-secure");
        if (parsedMinSecure > parsedVersion)
            throw new InvalidDataException($"--min-secure {minSecureVersion} is newer than --version {version}");
        if (string.IsNullOrWhiteSpace(commit))
            throw new InvalidDataException("--commit must not be empty");
        if (!File.Exists(zipPath))
            throw new FileNotFoundException($"zip not found: {zipPath}", zipPath);
        if (!File.Exists(launcherPath))
            throw new FileNotFoundException($"launcher not found: {launcherPath}", launcherPath);
        if (Directory.Exists(zipPath) || Directory.Exists(launcherPath))
            throw new InvalidDataException("zip and launcher must be files");

        var zipInfo = new FileInfo(zipPath);
        if (zipInfo.Length <= 0)
            throw new InvalidDataException($"zip is empty: {zipPath}");
        if (migrations is null || migrations.Length == 0 || migrations.Any(string.IsNullOrWhiteSpace))
            throw new InvalidDataException("migrations list must contain at least one SQL migration name");

        var zipName = $"bykami-booth-{version}-win-x64.zip";
        var manifest = new Manifest(
            Type: "release",
            Product: "bykami-booth",
            Version: version,
            Commit: commit.Trim(),
            CreatedAt: createdAt.ToUniversalTime(),
            MinSecureVersion: minSecureVersion,
            HalVersion: 1,
            Requires: new Requirements(22621),
            Files: [new ReleaseFile(zipName, zipInfo.Length, Sha256Hex(zipInfo.FullName))],
            Migrations: migrations,
            LauncherSha256: Sha256Hex(launcherPath));

        return JsonSerializer.SerializeToUtf8Bytes(manifest, JsonOptions);
    }

    private static IEnumerable<string> CandidateStarts()
    {
        yield return Directory.GetCurrentDirectory();
        yield return AppContext.BaseDirectory;
    }

    private static string[] ReadMigrations(string directory)
    {
        var names = Directory.GetFiles(directory, "*.sql", SearchOption.TopDirectoryOnly)
            .Select(Path.GetFileName)
            .OfType<string>()
            .OrderBy(name => name, StringComparer.Ordinal)
            .ToArray();
        if (names.Length == 0)
            throw new InvalidDataException($"no SQL migrations found under {directory}");
        return names;
    }

    private static string Sha256Hex(string path)
    {
        using var stream = File.OpenRead(path);
        return Convert.ToHexStringLower(SHA256.HashData(stream));
    }

    public static string Sign(byte[] manifest, ECDsa key)
    {
        var prefix = Encoding.UTF8.GetBytes(SigningPrefix);
        var message = new byte[prefix.Length + manifest.Length];
        Buffer.BlockCopy(prefix, 0, message, 0, prefix.Length);
        Buffer.BlockCopy(manifest, 0, message, prefix.Length, manifest.Length);
        var signature = key.SignData(message, HashAlgorithmName.SHA256,
            DSASignatureFormat.IeeeP1363FixedFieldConcatenation);
        if (signature.Length != 64)
            throw new CryptographicException("Expected a 64-byte ECDSA P-256 P1363 signature");
        return Convert.ToBase64String(signature);
    }
}
