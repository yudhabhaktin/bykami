using System.Globalization;
using Bykami.Booth.Core.Cloud;

namespace Bykami.Booth.Supervisor;

public sealed class SupervisorOptions
{
    public const string DefaultPipeName = "bykami-booth";
    public const string DefaultApiBaseUrl = BoothApiOptions.DefaultBaseUrl;

    public string Root { get; init; } = GetDefaultRoot();
    public string? InstallRoot { get; init; }
    internal string UpdateRoot => InstallRoot ?? Root;

    internal static string? InstalledRoot()
    {
        var directory = new DirectoryInfo(AppContext.BaseDirectory);
        return directory.Name.Equals("supervisor", StringComparison.OrdinalIgnoreCase) &&
            directory.Parent?.Parent?.Name.Equals("versions", StringComparison.OrdinalIgnoreCase) == true
            ? directory.Parent.Parent.Parent?.FullName : null;
    }

    public Uri ApiBaseUrl { get; init; } = new(DefaultApiBaseUrl);
    public string PipeName { get; init; } = DefaultPipeName;
    public string? AllowedClientRoot { get; init; }
    public string SupervisorVersion { get; init; } = SupervisorInfo.GetSupervisorVersion();
    public string LauncherVersion { get; init; } = "unknown";
    public TimeSpan StatusTimeout { get; init; } = TimeSpan.FromSeconds(30);
    public TimeSpan WatchdogInterval { get; init; } = TimeSpan.FromSeconds(1);
    public TimeSpan HeartbeatDefaultInterval { get; init; } = TimeSpan.FromSeconds(30);
    public TimeSpan HeartbeatJitter { get; init; } = TimeSpan.FromSeconds(5);
    public int HeartbeatFailureThreshold { get; init; } = 10;
    public TimeSpan HeartbeatFailureBackoff { get; init; } = TimeSpan.FromSeconds(120);
    public TimeSpan ExitGrace { get; init; } = TimeSpan.FromSeconds(5);
    public TimeSpan SkewWarning { get; init; } = TimeSpan.FromMinutes(2);
    public Func<TimeSpan, TimeSpan>? ApplyJitter { get; init; }
    public Func<long>? DiskFreeGbProvider { get; init; }
    public Func<string>? WindowsBuildProvider { get; init; }
    public Func<string>? MachineNameProvider { get; init; }
    public Func<string>? FingerprintProvider { get; init; }

    public string LogsDirectory => Path.Combine(Root, "logs");
    public string SecretsDirectory => Path.Combine(Root, "secrets");
    public string CredentialPath => Path.Combine(SecretsDirectory, "credential.bin");

    public static string GetDefaultRoot() => Path.Combine(
        Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData), "Bykami", "booth");

    public static string ResolveRoot(string[] args)
    {
        string? value = Argument(args, "--root");
        if (value is null && InstalledRoot() is string install)
        {
            string marker = Path.Combine(install, "state", "data-root");
            if (File.Exists(marker)) value = File.ReadAllText(marker).Trim();
        }
        return Path.GetFullPath(string.IsNullOrWhiteSpace(value) ? GetDefaultRoot() : value);
    }

    public void Validate()
    {
        if (string.IsNullOrWhiteSpace(Root))
            throw new InvalidOperationException("Supervisor option root is empty.");
        if (!Path.IsPathFullyQualified(Root))
            throw new InvalidOperationException("Supervisor option root must be an absolute path.");
        if (ApiBaseUrl is not { IsAbsoluteUri: true } ||
            ApiBaseUrl.Scheme is not ("http" or "https") ||
            !string.IsNullOrEmpty(ApiBaseUrl.Query) || !string.IsNullOrEmpty(ApiBaseUrl.Fragment))
            throw new InvalidOperationException(
                "Supervisor option api_base_url must be an absolute http(s) URL without query or fragment.");
        if (string.IsNullOrWhiteSpace(PipeName) || PipeName.IndexOfAny(['\\', '/', '\0']) >= 0)
            throw new InvalidOperationException("Supervisor option pipe name is invalid.");
        if (string.IsNullOrWhiteSpace(SupervisorVersion))
            throw new InvalidOperationException("Supervisor option version is empty.");
        if (string.IsNullOrWhiteSpace(LauncherVersion))
            throw new InvalidOperationException("Supervisor option launcher version is empty.");
        if (StatusTimeout <= TimeSpan.Zero || WatchdogInterval <= TimeSpan.Zero ||
            HeartbeatDefaultInterval <= TimeSpan.Zero || HeartbeatFailureThreshold <= 0 ||
            HeartbeatFailureBackoff < TimeSpan.Zero || ExitGrace < TimeSpan.Zero ||
            SkewWarning < TimeSpan.Zero || HeartbeatJitter < TimeSpan.Zero)
            throw new InvalidOperationException("Supervisor option timing values are out of range.");
    }

    public static string? Argument(string[] args, string name)
    {
        int index = Array.IndexOf(args, name);
        return index >= 0 && index + 1 < args.Length ? args[index + 1] : null;
    }

    public static bool TryParseApiBaseUrl(string? value, out Uri uri)
    {
        uri = new Uri(DefaultApiBaseUrl);
        if (string.IsNullOrWhiteSpace(value)) return false;
        if (!Uri.TryCreate(value.Trim(), UriKind.Absolute, out var parsed) ||
            parsed.Scheme is not ("http" or "https") ||
            !string.IsNullOrEmpty(parsed.Query) || !string.IsNullOrEmpty(parsed.Fragment))
            return false;
        uri = parsed;
        return true;
    }

    /// <summary>
    /// The service layout is <c>...\Booth\versions\&lt;v&gt;\supervisor\</c>, so
    /// the allowed client root defaults to <c>...\Booth\versions</c>. Development
    /// and tests override it with <c>--client-root</c>.
    /// </summary>
    public string ResolveAllowedClientRoot()
    {
        if (!string.IsNullOrWhiteSpace(AllowedClientRoot))
            return Path.GetFullPath(AllowedClientRoot);
        string baseDirectory = Path.TrimEndingDirectorySeparator(Path.GetFullPath(AppContext.BaseDirectory));
        if (string.Equals(Path.GetFileName(baseDirectory), "supervisor", StringComparison.OrdinalIgnoreCase) &&
            Directory.GetParent(baseDirectory)?.Parent is { } versions)
            return versions.FullName;
        return baseDirectory;
    }

    public static string FormatTimestamp(DateTimeOffset value)
        => value.ToUniversalTime().ToString("yyyy-MM-dd'T'HH:mm:ss.FFFFFFF'Z'", CultureInfo.InvariantCulture);
}
