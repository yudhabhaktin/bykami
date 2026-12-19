using System.IO;
using System.Windows;

namespace Bykami.Booth.App;

public partial class App : Application
{
    protected override async void OnStartup(StartupEventArgs e)
    {
        base.OnStartup(e);
        try
        {
            bool test = e.Args.Contains("--self-test");
            if (!test && !e.Args.Contains("--dev")) { Shutdown(1); return; }
            int index = Array.IndexOf(e.Args, "--root");
            string root = index >= 0 ? Path.GetFullPath(e.Args[index + 1]) :
                Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData), "Bykami", "booth");
            await using (var flow = await SimFlow.OpenAsync(root))
            {
                if (test) await flow.SelfTestAsync();
                else
                {
                    var window = new BoothWindow(flow);
                    var closed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
                    window.Closed += (_, _) => closed.TrySetResult();
                    window.Show();
                    await closed.Task;
                }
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
