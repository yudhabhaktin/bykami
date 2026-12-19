using Bykami.Booth.Core;
using Bykami.Booth.Supervisor;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Hosting;
using Microsoft.Extensions.Logging;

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
