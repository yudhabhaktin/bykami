using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Hosting;
using Microsoft.Extensions.Logging;

namespace Bykami.Booth.Supervisor;

internal static class Program
{
    public static async Task<int> Main(string[] args)
    {
        if (args is ["--enroll", ..])
        {
            using var handler = new SocketsHttpHandler { AllowAutoRedirect = false };
            return await EnrollAsync(args, handler, Console.Out, Console.Error);
        }

        if (args.Length > 0 && args[0] == "--self-test")
        {
            try
            {
                SupervisorSelfTest.Run(args);
                Console.WriteLine("self-test: ok");
                return 0;
            }
            catch (Exception error)
            {
                Console.Error.WriteLine(error.Message);
                return 1;
            }
        }

        if (args.Length > 0 && args[0] == "--restart-service")
            return await RestartServiceMode.RunAsync(args);

        string root = SupervisorOptions.ResolveRoot(args);
        DeviceSettings settings = DeviceSettings.Load(root);
        bool validApiBaseUrl = SupervisorOptions.TryParseApiBaseUrl(settings.ApiBaseUrl, out Uri parsed);
        Uri apiBaseUrl = validApiBaseUrl ? parsed : new Uri(SupervisorOptions.DefaultApiBaseUrl);
        bool warnApiBaseUrl = !validApiBaseUrl && !string.IsNullOrWhiteSpace(settings.ApiBaseUrl);
        string? clientRoot = SupervisorOptions.Argument(args, "--client-root");
        string? pipeName = SupervisorOptions.Argument(args, "--pipe-name");

        var options = new SupervisorOptions
        {
            Root = root,
            InstallRoot = SupervisorOptions.InstalledRoot(),
            ApiBaseUrl = apiBaseUrl,
            AllowedClientRoot = string.IsNullOrWhiteSpace(clientRoot) ? null : clientRoot,
            PipeName = string.IsNullOrWhiteSpace(pipeName) ? SupervisorOptions.DefaultPipeName : pipeName
        };

        var builder = Host.CreateApplicationBuilder(args);
        builder.Services.AddWindowsService(service => service.ServiceName = "BykamiBooth");
        builder.Logging.AddProvider(new RollingFileLoggerProvider(options.LogsDirectory));
        builder.Services.AddSingleton(options);
        builder.Services.AddSingleton<ICredentialStore>(_ => new DpapiCredentialStore(options.Root));
        builder.Services.AddSingleton(sp => new SupervisorEngine(
            options,
            sp.GetRequiredService<ICredentialStore>(),
            new SocketsHttpHandler { PooledConnectionLifetime = TimeSpan.FromMinutes(5) },
            sp.GetRequiredService<ILoggerFactory>()));
        builder.Services.AddSingleton<IHostedService>(sp => sp.GetRequiredService<SupervisorEngine>());

        using var host = builder.Build();
        if (warnApiBaseUrl)
        {
            host.Services.GetRequiredService<ILoggerFactory>().CreateLogger("Bykami.Booth.Supervisor")
                .LogWarning("Invalid api_base_url in device.json; using {Default}", SupervisorOptions.DefaultApiBaseUrl);
        }
        await host.RunAsync();
        return 0;
    }

    internal static async Task<int> EnrollAsync(string[] args, HttpMessageHandler handler,
        TextWriter output, TextWriter error, ICredentialStore? store = null)
    {
        try
        {
            if (args.Length < 2 || !EnrollmentCode.TryNormalize(args[1], out string code))
                throw new ArgumentException();
            string root = SupervisorOptions.ResolveRoot(args);
            if (!SupervisorOptions.TryParseApiBaseUrl(DeviceSettings.Load(root).ApiBaseUrl, out var url))
            {
                error.WriteLine("Invalid api_base_url in device.json.");
                return 1;
            }
            var options = new SupervisorOptions { Root = root, ApiBaseUrl = url };
            using var http = new HttpClient(handler, disposeHandler: false);
            var api = new BoothApiClient(http, new BoothApiOptions
            {
                Component = BoothComponent.Supervisor, BaseUrl = url, Version = options.SupervisorVersion
            });
            var result = await api.EnrollAsync(code, SupervisorInfo.Machine(options));
            var outlet = result.Outlet;
            (store ?? new DpapiCredentialStore(root)).Save(new BoothCredential(result.BoothId, result.Token,
                new CredentialOutlet(outlet.Id, outlet.Code, outlet.Timezone), DateTimeOffset.UtcNow));
            output.WriteLine($"enrolled {result.BoothId} {outlet.Code}");
            return 0;
        }
        catch (Exception ex)
        {
            // Never echo request arguments, response bodies or exception messages.
            error.WriteLine(ex switch
            {
                BoothApiException api when (int)api.StatusCode is 400 or 401 or 404 or 409 or 410 or 422 =>
                    $"Invalid, expired or spent enrollment code (HTTP {(int)api.StatusCode}). Request a fresh code.",
                BoothApiException api => $"Enrollment API returned HTTP {(int)api.StatusCode}.",
                BoothApiTransportException or HttpRequestException or OperationCanceledException =>
                    "Enrollment failed. Check network access and api_base_url.",
                ArgumentException => "Expected --enroll <8-character code> [--root <data directory>] and valid outlet details.",
                _ => "Enrollment failed. Check device.json, API response and credential directory permissions."
            });
            return 1;
        }
    }
}
