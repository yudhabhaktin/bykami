using System.IO;
using System.Windows;
using System.Windows.Threading;

namespace Bykami.Booth.App;

public partial class App : Application
{
    protected override async void OnStartup(StartupEventArgs e)
    {
        base.OnStartup(e);
        try
        {
            bool test = e.Args.Contains("--self-test");
            bool dev = test || e.Args.Contains("--dev");

            int index = Array.IndexOf(e.Args, "--root");
            string root = index >= 0 && index + 1 < e.Args.Length ? Path.GetFullPath(e.Args[index + 1]) :
                Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData), "Bykami", "booth");
            int pipeIndex = Array.IndexOf(e.Args, "--pipe-name");
            string? pipeName = pipeIndex >= 0 && pipeIndex + 1 < e.Args.Length ? e.Args[pipeIndex + 1] : null;
            bool restart = false;
            await using (var flow = await SimFlow.OpenAsync(root, dev))
            {
                if (test) await flow.SelfTestAsync();
                else
                {
                    BoothBridge? bridge = null;
                    try
                    {
                        if (!dev)
                        {
                            bridge = new BoothBridge(root, flow, Dispatcher.CurrentDispatcher, pipeName);
                            await bridge.InitializeAsync();
                        }
                        var window = new BoothWindow(flow, bridge);
                        var closed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
                        window.Closed += (_, _) => closed.TrySetResult();
                        window.Show();
                        bridge?.Start();
                        await closed.Task;
                        restart = window.Restart;
                    }
                    finally
                    {
                        if (bridge is not null) await bridge.DisposeAsync();
                    }
                }
            }
            if (restart)
            {
                var info = new System.Diagnostics.ProcessStartInfo(Environment.ProcessPath!);
                if (Path.GetFileNameWithoutExtension(info.FileName) == "dotnet")
                    info.ArgumentList.Add(typeof(App).Assembly.Location);
                foreach (var arg in e.Args) info.ArgumentList.Add(arg);
                System.Diagnostics.Process.Start(info);
            }
            Shutdown(0);
        }
        catch (Exception error)
        {
            Console.Error.WriteLine(error.GetType().Name);
            Shutdown(1);
        }
    }
}
