using System.Diagnostics;
using System.Text;

namespace Bykami.Booth.Launcher.Tests;

internal sealed class TempDirectory : IDisposable
{
    public TempDirectory()
    {
        Root = Path.Combine(Path.GetTempPath(), "bykami-launcher-tests-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(Root);
    }

    public string Root { get; }

    public void Dispose()
    {
        try
        {
            Directory.Delete(Root, recursive: true);
        }
        catch (IOException)
        {
        }
        catch (UnauthorizedAccessException)
        {
        }
    }
}

internal sealed record ProcessResult(int ExitCode, string Stdout, string Stderr);

internal static class LauncherCli
{
    private const string RuntimeConfig =
        """{"runtimeOptions":{"tfm":"net10.0","framework":{"name":"Microsoft.NETCore.App","version":"10.0.0"}}}""";

    public static ProcessResult Run(params string[] args) => RunAsync(args, null).GetAwaiter().GetResult();

    public static async Task<ProcessResult> RunAsync(string[] args, IReadOnlyDictionary<string, string>? environment = null)
    {
        string configPath = Path.Combine(Path.GetTempPath(),
            "bykami-launcher-test-" + Guid.NewGuid().ToString("N") + ".runtimeconfig.json");
        File.WriteAllText(configPath, RuntimeConfig, new UTF8Encoding(false));
        try
        {
            var startInfo = new ProcessStartInfo
            {
                FileName = Environment.GetEnvironmentVariable("DOTNET_HOST_PATH") ?? "dotnet",
                UseShellExecute = false,
                RedirectStandardOutput = true,
                RedirectStandardError = true
            };
            startInfo.ArgumentList.Add("exec");
            startInfo.ArgumentList.Add("--runtimeconfig");
            startInfo.ArgumentList.Add(configPath);
            startInfo.ArgumentList.Add(typeof(LauncherInfo).Assembly.Location);
            foreach (string arg in args) startInfo.ArgumentList.Add(arg);
            if (environment is not null)
            {
                foreach (KeyValuePair<string, string> pair in environment)
                    startInfo.Environment[pair.Key] = pair.Value;
            }
            using var process = Process.Start(startInfo)
                ?? throw new InvalidOperationException("Could not start dotnet launcher");
            Task<string> stdout = process.StandardOutput.ReadToEndAsync();
            Task<string> stderr = process.StandardError.ReadToEndAsync();
            using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(30));
            try
            {
                await process.WaitForExitAsync(timeout.Token);
            }
            catch (OperationCanceledException)
            {
                process.Kill(entireProcessTree: true);
                throw new TimeoutException("Launcher process timed out");
            }
            return new ProcessResult(process.ExitCode, await stdout, await stderr);
        }
        finally
        {
            File.Delete(configPath);
        }
    }
}
