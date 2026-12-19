using System.Text.Json;

namespace Bykami.Booth.Launcher;

internal sealed record RollbackPlan(string PreviousVersion, string PointerPath, string ServiceBinaryPath);

internal static class LauncherRollback
{
    public static RollbackPlan Prepare(string root)
    {
        string updateStatePath = LauncherLayout.UpdateStatePath(root);
        if (!File.Exists(updateStatePath))
            throw new InvalidDataException($"missing update state file: {updateStatePath}");
        string previous = ReadPreviousVersion(updateStatePath);
        string supervisorPath = LauncherLayout.SupervisorExecutablePath(root, previous);
        if (!File.Exists(supervisorPath))
            throw new InvalidDataException(
                $"previous Supervisor executable not found for version {previous}: {supervisorPath}");
        return new RollbackPlan(previous, LauncherLayout.CurrentVersionPath(root), supervisorPath);
    }

    public static string ReadPreviousVersion(string updateStatePath)
    {
        byte[] bytes;
        try
        {
            bytes = File.ReadAllBytes(updateStatePath);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            throw new InvalidDataException($"cannot read update state file {updateStatePath}: {error.Message}", error);
        }
        try
        {
            using JsonDocument document = JsonDocument.Parse(bytes);
            if (document.RootElement.ValueKind != JsonValueKind.Object)
                throw new InvalidDataException($"invalid update state in {updateStatePath}: expected a JSON object");
            if (!document.RootElement.TryGetProperty("previous", out JsonElement previousElement) ||
                previousElement.ValueKind != JsonValueKind.String)
                throw new InvalidDataException($"invalid update state in {updateStatePath}: missing string previous");
            if (!BoothVersion.TryParse(previousElement.GetString(), out string previous))
                throw new InvalidDataException(
                    $"invalid update state in {updateStatePath}: previous must be major.minor.patch");
            return previous;
        }
        catch (JsonException error)
        {
            throw new InvalidDataException($"invalid update state in {updateStatePath}: {error.Message}", error);
        }
    }

    public static void Execute(RollbackPlan plan, Action<string, string> writePointer, Action<string> configureAndStartService)
    {
        ArgumentNullException.ThrowIfNull(plan);
        ArgumentNullException.ThrowIfNull(writePointer);
        ArgumentNullException.ThrowIfNull(configureAndStartService);
        writePointer(plan.PointerPath, plan.PreviousVersion);
        configureAndStartService(plan.ServiceBinaryPath);
    }
}

internal static class LauncherRollbackRunner
{
    public static void Run(string root)
    {
        RollbackPlan plan = LauncherRollback.Prepare(root);
        if (!OperatingSystem.IsWindows())
            throw new PlatformNotSupportedException("--rollback requires Windows");
        LauncherRollback.Execute(plan,
            static (path, value) => AtomicFile.WriteAllText(path, value),
            static binaryPath => WindowsServiceControl.SetBinaryPathAndStart(
                LauncherLayout.ServiceName, binaryPath));
    }
}
