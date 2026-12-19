using Bykami.Booth.Core;

namespace Bykami.Booth.Supervisor;

public static class SupervisorSelfTest
{
    public static void Run(string[] args)
    {
        string root = SupervisorOptions.ResolveRoot(args);
        string temp = Path.Combine(Path.GetTempPath(), "bykami-supervisor-selftest-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(temp);
        try
        {
            string sourcePath = Path.Combine(root, "booth.db");
            string copyPath = Path.Combine(temp, "booth.db");
            if (File.Exists(sourcePath)) CopyShared(sourcePath, copyPath);
            using (Store.Open(copyPath, enableWal: false, backupBeforeMigrate: false))
            {
                // Opening the copy checks embedded migrations against a fresh or copied DB.
            }
            DeviceSettings settings = DeviceSettings.Load(root);
            bool validApiBaseUrl = SupervisorOptions.TryParseApiBaseUrl(settings.ApiBaseUrl, out Uri parsed);
            string? clientRoot = SupervisorOptions.Argument(args, "--client-root");
            string? pipeName = SupervisorOptions.Argument(args, "--pipe-name");
            var options = new SupervisorOptions
            {
                Root = root,
                ApiBaseUrl = validApiBaseUrl ? parsed : new Uri(SupervisorOptions.DefaultApiBaseUrl),
                AllowedClientRoot = string.IsNullOrWhiteSpace(clientRoot) ? null : clientRoot,
                PipeName = string.IsNullOrWhiteSpace(pipeName) ? SupervisorOptions.DefaultPipeName : pipeName
            };
            options.Validate();
        }
        finally
        {
            try
            {
                Directory.Delete(temp, recursive: true);
            }
            catch (IOException)
            {
            }
            catch (UnauthorizedAccessException)
            {
            }
        }
    }

    private static void CopyShared(string sourcePath, string destinationPath)
    {
        using var input = new FileStream(sourcePath, FileMode.Open, FileAccess.Read,
            FileShare.ReadWrite | FileShare.Delete);
        using var output = new FileStream(destinationPath, FileMode.CreateNew, FileAccess.Write, FileShare.None);
        input.CopyTo(output);
        output.Flush(flushToDisk: true);
    }
}
