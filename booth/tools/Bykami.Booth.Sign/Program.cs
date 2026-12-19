using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Bykami.Booth.Core;

namespace Bykami.Booth.Sign;

internal static class Program
{
    private static int Main(string[] args)
    {
        try
        {
            if (args.Length == 0)
                throw new UsageException("usage: Bykami.Booth.Sign <genkey|pubkey|sign|manifest|verify|self-test> [options]");
            var command = args[0];
            var options = ParseOptions(args.AsSpan(1));
            switch (command)
            {
                case "genkey":
                    GenKey(options);
                    break;
                case "pubkey":
                    PubKey(options);
                    break;
                case "sign":
                    Sign(options);
                    break;
                case "manifest":
                    Manifest(options);
                    break;
                case "verify":
                    Verify(options);
                    break;
                case "self-test":
                    AllowOnly(options);
                    SelfTest();
                    break;
                default:
                    throw new UsageException($"unknown command: {command}");
            }
            return 0;
        }
        catch (UsageException ex)
        {
            Console.Error.WriteLine(ex.Message);
            return 2;
        }
        catch (Exception ex)
        {
            Console.Error.WriteLine(ex.Message);
            return 1;
        }
    }

    private static Dictionary<string, string> ParseOptions(ReadOnlySpan<string> args)
    {
        var options = new Dictionary<string, string>(StringComparer.Ordinal);
        for (var i = 0; i < args.Length; i += 2)
        {
            if (!args[i].StartsWith("--", StringComparison.Ordinal) || args[i].Length <= 2)
                throw new UsageException($"unexpected argument: {args[i]}");
            if (i + 1 >= args.Length)
                throw new UsageException($"missing value for {args[i]}");
            if (!options.TryAdd(args[i][2..], args[i + 1]))
                throw new UsageException($"duplicate option: {args[i]}");
        }
        return options;
    }

    private static string Required(IReadOnlyDictionary<string, string> options, string name)
    {
        if (!options.TryGetValue(name, out var value) || string.IsNullOrWhiteSpace(value))
            throw new UsageException($"missing required option --{name}");
        return value;
    }

    private static void AllowOnly(IReadOnlyDictionary<string, string> options, params string[] names)
    {
        foreach (var key in options.Keys)
        {
            if (!names.Contains(key, StringComparer.Ordinal))
                throw new UsageException($"unknown option --{key}");
        }
    }

    private static void GenKey(IReadOnlyDictionary<string, string> options)
    {
        AllowOnly(options, "out");
        var path = Required(options, "out");
        if (File.Exists(path))
            throw new IOException($"refusing to overwrite existing key file: {path}");
        using var key = ECDsa.Create(ECCurve.NamedCurves.nistP256);
        var pem = key.ExportPkcs8PrivateKeyPem();
        WriteFile(path, Encoding.UTF8.GetBytes(pem));
        Console.WriteLine($"wrote {path}");
    }

    private static void PubKey(IReadOnlyDictionary<string, string> options)
    {
        AllowOnly(options, "key");
        using var key = LoadPrivateKey(Required(options, "key"));
        var pem = key.ExportSubjectPublicKeyInfoPem();
        Console.Write(pem.EndsWith('\n') ? pem : pem + "\n");
    }

    private static void Sign(IReadOnlyDictionary<string, string> options)
    {
        AllowOnly(options, "manifest", "key", "out");
        var manifestPath = Required(options, "manifest");
        var keyPath = Required(options, "key");
        var outPath = Required(options, "out");
        var manifest = File.ReadAllBytes(manifestPath);
        using var key = LoadPrivateKey(keyPath);
        var signature = ReleaseManifest.Sign(manifest, key);
        WriteFile(outPath, Encoding.ASCII.GetBytes(signature + "\n"));
    }

    private static void Manifest(IReadOnlyDictionary<string, string> options)
    {
        AllowOnly(options, "version", "commit", "zip", "launcher", "min-secure", "out");
        var version = Required(options, "version");
        var minSecure = Required(options, "min-secure");
        var parsedVersion = ReleaseManifest.ParseVersion(version, "version");
        var parsedMin = ReleaseManifest.ParseVersion(minSecure, "min-secure");
        if (parsedMin > parsedVersion)
            throw new InvalidDataException($"--min-secure {minSecure} is newer than --version {version}");
        var commit = Required(options, "commit");
        var zipPath = Required(options, "zip");
        var launcherPath = Required(options, "launcher");
        var outPath = Required(options, "out");
        var migrations = ReleaseManifest.DiscoverMigrations();
        var bytes = ReleaseManifest.Build(version, commit, zipPath, launcherPath, minSecure, migrations, DateTimeOffset.UtcNow);
        WriteFile(outPath, bytes);
    }

    private static void Verify(IReadOnlyDictionary<string, string> options)
    {
        AllowOnly(options, "manifest", "sig", "pubkey");
        var manifestPath = Required(options, "manifest");
        var sigPath = Required(options, "sig");
        var pubPath = Required(options, "pubkey");
        var manifest = File.ReadAllBytes(manifestPath);
        var signature = File.ReadAllText(sigPath).Trim();
        using var key = LoadPublicKey(pubPath);

        string version;
        using (var doc = JsonDocument.Parse(manifest))
        {
            if (doc.RootElement.ValueKind != JsonValueKind.Object
                || !doc.RootElement.TryGetProperty("version", out var element)
                || element.ValueKind != JsonValueKind.String
                || string.IsNullOrWhiteSpace(element.GetString()))
                throw new InvalidDataException("manifest has no string version");
            version = element.GetString()!;
        }

        var verified = Updates.Verify(manifest, signature, key, version);
        Console.WriteLine($"verified {verified.Product} {verified.Version}: {verified.Files[0].Name}");
    }

    private static void SelfTest()
    {
        var temp = Path.Combine(Path.GetTempPath(), "bykami-booth-sign-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(temp);
        try
        {
            var zipPath = Path.Combine(temp, "bykami-booth-1.0.1-win-x64.zip");
            var launcherPath = Path.Combine(temp, "Bykami.Booth.Launcher.exe");
            File.WriteAllBytes(zipPath, Encoding.UTF8.GetBytes("synthetic release zip"));
            File.WriteAllBytes(launcherPath, Encoding.UTF8.GetBytes("synthetic launcher"));

            var migrations = ReleaseManifest.DiscoverMigrations();
            var manifest = ReleaseManifest.Build("1.0.1", "0123456789abcdef0123456789abcdef01234567",
                zipPath, launcherPath, "0.0.1", migrations, DateTimeOffset.UtcNow);

            using var key = ECDsa.Create(ECCurve.NamedCurves.nistP256);
            var signature = ReleaseManifest.Sign(manifest, key);

            // Verify through the same public-key PEM shape the installer/API receive.
            var publicPem = key.ExportSubjectPublicKeyInfoPem();
            using var publicKey = ECDsa.Create();
            publicKey.ImportFromPem(publicPem);
            var verified = Updates.Verify(manifest, signature, publicKey, "1.0.1");
            if (verified.Product != "bykami-booth" || verified.Files.Length != 1
                || verified.Files[0].Name != "bykami-booth-1.0.1-win-x64.zip"
                || !verified.Files[0].Matches(File.ReadAllBytes(zipPath))
                || verified.Migrations.Length != migrations.Length)
                throw new InvalidDataException("verified synthetic manifest did not match expectations");

            // Any byte change after signing must be rejected by Core.
            var tampered = new byte[manifest.Length + 1];
            manifest.CopyTo(tampered, 0);
            tampered[^1] = (byte)' ';
            var rejected = false;
            try
            {
                Updates.Verify(tampered, signature, publicKey, "1.0.1");
            }
            catch (CryptographicException)
            {
                rejected = true;
            }
            catch (InvalidDataException)
            {
                rejected = true;
            }
            catch (JsonException)
            {
                rejected = true;
            }
            if (!rejected)
                throw new InvalidDataException("tampered manifest was accepted");

            Console.WriteLine("self-test: ok");
        }
        finally
        {
            try
            {
                Directory.Delete(temp, recursive: true);
            }
            catch
            {
                // Temp cleanup is best-effort.
            }
        }
    }

    private static ECDsa LoadPrivateKey(string path)
    {
        var pem = File.ReadAllText(path);
        var key = ECDsa.Create();
        try
        {
            key.ImportFromPem(pem);
            var parameters = key.ExportParameters(includePrivateParameters: true);
            if (parameters.D is null || parameters.D.Length == 0)
                throw new InvalidDataException("expected a private key PEM");
            EnsureP256(key, "private");
            return key;
        }
        catch
        {
            key.Dispose();
            throw;
        }
    }

    private static ECDsa LoadPublicKey(string path)
    {
        var pem = File.ReadAllText(path);
        if (pem.Contains("PRIVATE KEY", StringComparison.Ordinal))
            throw new InvalidDataException("expected a PUBLIC KEY PEM, not a private key");
        var key = ECDsa.Create();
        try
        {
            key.ImportFromPem(pem);
            EnsureP256(key, "public");
            return key;
        }
        catch
        {
            key.Dispose();
            throw;
        }
    }

    private static void EnsureP256(ECDsa key, string label)
    {
        var parameters = key.ExportParameters(includePrivateParameters: false);
        if (!parameters.Curve.IsNamed || parameters.Curve.Oid.Value != ECCurve.NamedCurves.nistP256.Oid.Value)
            throw new InvalidDataException($"expected an ECDSA P-256 {label} key");
    }

    private static void WriteFile(string path, byte[] bytes)
    {
        var fullPath = Path.GetFullPath(path);
        var directory = Path.GetDirectoryName(fullPath);
        if (!string.IsNullOrEmpty(directory))
            Directory.CreateDirectory(directory);
        File.WriteAllBytes(fullPath, bytes);
    }

    private sealed class UsageException(string message) : Exception(message);
}
