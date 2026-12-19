namespace Bykami.Booth.Launcher;

internal enum LauncherMode
{
    Run,
    SelfTest,
    Rollback,
    Version
}

internal sealed record LauncherInvocation(
    LauncherMode Mode,
    string Root,
    bool RootFromArgument,
    string[] ForwardedArgs);

internal static class LauncherCommand
{
    public static LauncherInvocation Parse(IReadOnlyList<string> args, string baseDirectory)
    {
        ArgumentNullException.ThrowIfNull(args);
        ArgumentException.ThrowIfNullOrWhiteSpace(baseDirectory);
        var forwarded = new List<string>();
        LauncherMode? mode = null;
        string? rootArgument = null;
        for (int i = 0; i < args.Count; i++)
        {
            string arg = args[i];
            switch (arg)
            {
                case "--self-test":
                    SetMode(ref mode, LauncherMode.SelfTest);
                    break;
                case "--rollback":
                    SetMode(ref mode, LauncherMode.Rollback);
                    break;
                case "--version":
                    SetMode(ref mode, LauncherMode.Version);
                    break;
                case "--booth-root":
                    if (i + 1 >= args.Count)
                        throw new ArgumentException("missing value for --booth-root");
                    rootArgument = RequireDirectory(args[++i]);
                    break;
                default:
                    if (arg.StartsWith("--booth-root=", StringComparison.Ordinal))
                    {
                        rootArgument = RequireDirectory(arg["--booth-root=".Length..]);
                    }
                    else
                    {
                        forwarded.Add(arg);
                    }
                    break;
            }
        }
        LauncherMode selected = mode ?? LauncherMode.Run;
        string root = rootArgument is null
            ? LauncherLayout.ResolveDefaultRoot(baseDirectory)
            : Path.GetFullPath(rootArgument);
        return new LauncherInvocation(selected, root, rootArgument is not null, forwarded.ToArray());
    }

    private static void SetMode(ref LauncherMode? mode, LauncherMode next)
    {
        if (mode is not null && mode != next)
            throw new ArgumentException("launcher options --self-test, --rollback and --version are mutually exclusive");
        mode = next;
    }

    private static string RequireDirectory(string value)
    {
        if (string.IsNullOrWhiteSpace(value))
            throw new ArgumentException("--booth-root requires a directory");
        return value.Trim();
    }
}
