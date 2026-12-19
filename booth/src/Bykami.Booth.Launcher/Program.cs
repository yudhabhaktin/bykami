namespace Bykami.Booth.Launcher;

internal static class Program
{
    public static int Main(string[] args)
    {
        try
        {
            LauncherInvocation invocation = LauncherCommand.Parse(args, AppContext.BaseDirectory);
            switch (invocation.Mode)
            {
                case LauncherMode.Version:
                    Console.WriteLine(LauncherInfo.Version);
                    return 0;
                case LauncherMode.SelfTest:
                    LauncherSelfTest.Run();
                    Console.WriteLine("self-test: ok");
                    return 0;
                case LauncherMode.Rollback:
                    LauncherRollbackRunner.Run(invocation.Root);
                    return 0;
                default:
                    return LauncherRunner.Run(invocation.Root, invocation.ForwardedArgs);
            }
        }
        catch (Exception error)
        {
            Console.Error.WriteLine(error.Message);
            return 1;
        }
    }
}
