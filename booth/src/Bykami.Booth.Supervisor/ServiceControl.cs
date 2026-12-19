using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;

namespace Bykami.Booth.Supervisor;

public enum ServiceState
{
    Stopped,
    StartPending,
    StopPending,
    Running,
    ContinuePending,
    PausePending,
    Paused,
    Unknown
}

public interface IServiceController
{
    void ChangeImagePath(string binaryPath);
    ServiceState QueryState();
    void Stop();
    void Start();
}

public sealed class WindowsServiceController : IServiceController
{
    private const uint ScManagerConnect = 0x0001;
    private const uint ServiceQueryStatus = 0x0004;
    private const uint ServiceChangeConfig = 0x0002;
    private const uint ServiceStart = 0x0010;
    private const uint ServiceStop = 0x0020;
    private const uint ServiceNoChange = 0xFFFFFFFF;
    private const uint ServiceControlStop = 0x00000001;
    private const int ErrorServiceAlreadyRunning = 1056;
    private const int ErrorServiceNotActive = 1062;

    private readonly string serviceName;

    public WindowsServiceController(string serviceName = RestartServiceMode.DefaultServiceName)
    {
        if (string.IsNullOrWhiteSpace(serviceName))
            throw new ArgumentException("Service name is required.", nameof(serviceName));
        this.serviceName = serviceName;
    }

    public void ChangeImagePath(string binaryPath)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(binaryPath);
        EnsureWindows();
        nint manager = OpenManager();
        try
        {
            nint service = OpenServiceHandle(manager, ServiceQueryStatus | ServiceChangeConfig | ServiceStart | ServiceStop);
            try
            {
                string quotedPath = "\"" + binaryPath + "\"";
                if (!ChangeServiceConfigW(service, ServiceNoChange, ServiceNoChange, ServiceNoChange,
                        quotedPath, null, out _, null, null, null, null))
                    throw Win32Error($"ChangeServiceConfig({serviceName})");
            }
            finally
            {
                CloseServiceHandle(service);
            }
        }
        finally
        {
            CloseServiceHandle(manager);
        }
    }

    public ServiceState QueryState()
    {
        EnsureWindows();
        nint manager = OpenManager();
        try
        {
            nint service = OpenServiceHandle(manager, ServiceQueryStatus);
            try
            {
                return QueryState(service);
            }
            finally
            {
                CloseServiceHandle(service);
            }
        }
        finally
        {
            CloseServiceHandle(manager);
        }
    }

    public void Stop()
    {
        EnsureWindows();
        nint manager = OpenManager();
        try
        {
            nint service = OpenServiceHandle(manager, ServiceQueryStatus | ServiceStop);
            try
            {
                if (QueryState(service) == ServiceState.Stopped) return;
                var status = new ServiceStatus();
                if (!ControlService(service, ServiceControlStop, ref status))
                {
                    int code = Marshal.GetLastWin32Error();
                    if (code != ErrorServiceNotActive) throw Win32Error($"ControlService stop({serviceName})", code);
                }
            }
            finally
            {
                CloseServiceHandle(service);
            }
        }
        finally
        {
            CloseServiceHandle(manager);
        }
    }

    public void Start()
    {
        EnsureWindows();
        nint manager = OpenManager();
        try
        {
            nint service = OpenServiceHandle(manager, ServiceQueryStatus | ServiceStart);
            try
            {
                if (QueryState(service) == ServiceState.Running) return;
                if (!StartServiceW(service, 0, 0))
                {
                    int code = Marshal.GetLastWin32Error();
                    if (code != ErrorServiceAlreadyRunning)
                        throw Win32Error($"StartService({serviceName})", code);
                }
            }
            finally
            {
                CloseServiceHandle(service);
            }
        }
        finally
        {
            CloseServiceHandle(manager);
        }
    }

    private static void EnsureWindows()
    {
        if (!OperatingSystem.IsWindows())
            throw new PlatformNotSupportedException("Windows service control is only available on Windows.");
    }

    private static nint OpenManager()
    {
        nint manager = OpenSCManagerW(null, null, ScManagerConnect);
        if (manager == 0) throw Win32Error("OpenSCManager");
        return manager;
    }

    private nint OpenServiceHandle(nint manager, uint access)
    {
        nint service = OpenServiceW(manager, serviceName, access);
        if (service == 0) throw Win32Error($"OpenService({serviceName})");
        return service;
    }

    private static ServiceState QueryState(nint service)
    {
        if (!QueryServiceStatus(service, out ServiceStatus status))
            throw Win32Error("QueryServiceStatus");
        return status.CurrentState switch
        {
            1 => ServiceState.Stopped,
            2 => ServiceState.StartPending,
            3 => ServiceState.StopPending,
            4 => ServiceState.Running,
            5 => ServiceState.ContinuePending,
            6 => ServiceState.PausePending,
            7 => ServiceState.Paused,
            _ => ServiceState.Unknown
        };
    }

    private static Win32Exception Win32Error(string operation, int? errorCode = null)
    {
        int code = errorCode ?? Marshal.GetLastWin32Error();
        return new Win32Exception(code, $"{operation} failed: {new Win32Exception(code).Message}");
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct ServiceStatus
    {
        public uint ServiceType;
        public uint CurrentState;
        public uint ControlsAccepted;
        public uint Win32ExitCode;
        public uint ServiceSpecificExitCode;
        public uint CheckPoint;
        public uint WaitHint;
    }

    [DllImport("advapi32.dll", EntryPoint = "OpenSCManagerW", CharSet = CharSet.Unicode, SetLastError = true,
        ExactSpelling = true)]
    private static extern nint OpenSCManagerW(string? machineName, string? databaseName, uint desiredAccess);

    [DllImport("advapi32.dll", EntryPoint = "OpenServiceW", CharSet = CharSet.Unicode, SetLastError = true,
        ExactSpelling = true)]
    private static extern nint OpenServiceW(nint serviceManager, string serviceName, uint desiredAccess);

    [DllImport("advapi32.dll", EntryPoint = "ChangeServiceConfigW", CharSet = CharSet.Unicode, SetLastError = true,
        ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool ChangeServiceConfigW(nint service, uint serviceType, uint startType, uint errorControl,
        string? binaryPathName, string? loadOrderGroup, out uint tagId, string? dependencies,
        string? serviceStartName, string? password, string? displayName);

    [DllImport("advapi32.dll", EntryPoint = "QueryServiceStatus", SetLastError = true, ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool QueryServiceStatus(nint service, out ServiceStatus serviceStatus);

    [DllImport("advapi32.dll", EntryPoint = "ControlService", SetLastError = true, ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool ControlService(nint service, uint control, ref ServiceStatus serviceStatus);

    [DllImport("advapi32.dll", EntryPoint = "StartServiceW", CharSet = CharSet.Unicode, SetLastError = true,
        ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool StartServiceW(nint service, uint numServiceArgs, nint serviceArgVectors);

    [DllImport("advapi32.dll", EntryPoint = "CloseServiceHandle", SetLastError = true, ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool CloseServiceHandle(nint serviceHandle);
}

public static class RestartServiceRunner
{
    public static async Task RunAsync(IServiceController controller, TimeSpan stopTimeout, TimeSpan startTimeout,
        TimeSpan pollInterval, TimeProvider? timeProvider = null,
        Func<TimeSpan, CancellationToken, Task>? delay = null, CancellationToken cancellationToken = default)
    {
        ArgumentNullException.ThrowIfNull(controller);
        TimeProvider time = timeProvider ?? TimeProvider.System;
        delay ??= (delta, token) => Task.Delay(delta, time, token);
        if (pollInterval <= TimeSpan.Zero) pollInterval = TimeSpan.FromMilliseconds(50);

        ServiceState state = controller.QueryState();
        if (state != ServiceState.Stopped)
        {
            if (state != ServiceState.StopPending) controller.Stop();
            await WaitForAsync(controller, ServiceState.Stopped, stopTimeout, pollInterval, "stop", time, delay,
                cancellationToken);
        }
        state = controller.QueryState();
        if (state != ServiceState.Running)
        {
            if (state != ServiceState.StartPending) controller.Start();
            await WaitForAsync(controller, ServiceState.Running, startTimeout, pollInterval, "start", time, delay,
                cancellationToken);
        }
    }

    private static async Task WaitForAsync(IServiceController controller, ServiceState expected, TimeSpan timeout,
        TimeSpan pollInterval, string action, TimeProvider time,
        Func<TimeSpan, CancellationToken, Task> delay, CancellationToken cancellationToken)
    {
        DateTimeOffset deadline = time.GetUtcNow() + timeout;
        while (true)
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (controller.QueryState() == expected) return;
            DateTimeOffset now = time.GetUtcNow();
            if (now >= deadline)
                throw new TimeoutException(
                    $"Timed out waiting for the {RestartServiceMode.DefaultServiceName} service to {action}.");
            TimeSpan wait = deadline - now;
            if (wait > pollInterval) wait = pollInterval;
            if (wait <= TimeSpan.Zero) wait = TimeSpan.FromMilliseconds(1);
            await delay(wait, cancellationToken);
        }
    }
}

internal static class RestartServiceMode
{
    public const string DefaultServiceName = "BykamiBooth";

    public static async Task<int> RunAsync(string[] args, IServiceController? controller = null,
        UpdaterOptions? options = null, TimeProvider? timeProvider = null,
        Func<TimeSpan, CancellationToken, Task>? delay = null, CancellationToken cancellationToken = default)
    {
        try
        {
            UpdaterOptions settings = options ?? new UpdaterOptions();
            IServiceController service = controller ?? new WindowsServiceController(DefaultServiceName);
            await RestartServiceRunner.RunAsync(service, settings.ServiceStopTimeout, settings.ServiceStartTimeout,
                settings.ServicePollInterval, timeProvider, delay, cancellationToken);
            Console.WriteLine("restart-service: ok");
            return 0;
        }
        catch (Exception error) when (error is not OperationCanceledException || !cancellationToken.IsCancellationRequested)
        {
            Console.Error.WriteLine(error.Message);
            return 1;
        }
    }
}

internal static class CommandLine
{
    public static string Quote(string arg)
    {
        ArgumentNullException.ThrowIfNull(arg);
        if (arg.Length == 0) return "\"\"";
        if (arg.IndexOfAny([' ', '\t', '\n', '\v', '"']) < 0) return arg;
        var builder = new StringBuilder("\"");
        int backslashes = 0;
        foreach (char c in arg)
        {
            if (c == '\\')
            {
                backslashes++;
                continue;
            }
            if (c == '"')
            {
                builder.Append('\\', backslashes * 2 + 1);
                builder.Append('"');
                backslashes = 0;
                continue;
            }
            if (backslashes > 0)
            {
                builder.Append('\\', backslashes);
                backslashes = 0;
            }
            builder.Append(c);
        }
        if (backslashes > 0) builder.Append('\\', backslashes * 2);
        builder.Append('"');
        return builder.ToString();
    }

    public static string Join(string executablePath, IReadOnlyList<string> arguments)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(executablePath);
        ArgumentNullException.ThrowIfNull(arguments);
        return arguments.Count == 0
            ? Quote(executablePath)
            : Quote(executablePath) + " " + string.Join(' ', arguments.Select(Quote));
    }
}

internal static class DetachedProcess
{
    private const uint CreateBreakawayFromJob = 0x01000000;
    private const uint CreateNewProcessGroup = 0x00000200;
    private const uint CreateNoWindow = 0x08000000;
    private const int ErrorAccessDenied = 5;

    public static void Start(string executablePath, IReadOnlyList<string> arguments)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(executablePath);
        ArgumentNullException.ThrowIfNull(arguments);
        if (!OperatingSystem.IsWindows())
        {
            var info = new ProcessStartInfo
            {
                FileName = executablePath,
                UseShellExecute = false,
                CreateNoWindow = true
            };
            foreach (string argument in arguments) info.ArgumentList.Add(argument);
            using Process? process = Process.Start(info)
                ?? throw new InvalidOperationException("Could not start the detached process.");
            return;
        }
        string commandLine = CommandLine.Join(executablePath, arguments);
        string? workingDirectory = Path.GetDirectoryName(Path.GetFullPath(executablePath));
        if (TryCreateProcess(executablePath, commandLine, workingDirectory,
                CreateBreakawayFromJob | CreateNewProcessGroup | CreateNoWindow))
            return;
        int error = Marshal.GetLastWin32Error();
        if (error == ErrorAccessDenied && TryCreateProcess(executablePath, commandLine, workingDirectory,
                CreateNewProcessGroup | CreateNoWindow))
            return;
        int finalError = error == ErrorAccessDenied ? Marshal.GetLastWin32Error() : error;
        throw new Win32Exception(finalError,
            $"Could not start detached process: {new Win32Exception(finalError).Message}");
    }

    private static bool TryCreateProcess(string applicationName, string commandLine, string? workingDirectory,
        uint creationFlags)
    {
        var startup = new StartupInfo { cb = Marshal.SizeOf<StartupInfo>() };
        var line = new StringBuilder(commandLine);
        if (!CreateProcessW(applicationName, line, 0, 0, false, creationFlags, 0, workingDirectory, ref startup,
                out ProcessInformation process))
            return false;
        if (process.Thread != 0) CloseHandle(process.Thread);
        if (process.Process != 0) CloseHandle(process.Process);
        return true;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct StartupInfo
    {
        public int cb;
        public nint lpReserved;
        public nint lpDesktop;
        public nint lpTitle;
        public int dwX;
        public int dwY;
        public int dwXSize;
        public int dwYSize;
        public int dwXCountChars;
        public int dwYCountChars;
        public int dwFillAttribute;
        public int dwFlags;
        public short wShowWindow;
        public short cbReserved2;
        public nint lpReserved2;
        public nint hStdInput;
        public nint hStdOutput;
        public nint hStdError;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct ProcessInformation
    {
        public nint Process;
        public nint Thread;
        public uint ProcessId;
        public uint ThreadId;
    }

    [DllImport("kernel32.dll", EntryPoint = "CreateProcessW", CharSet = CharSet.Unicode, SetLastError = true,
        ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool CreateProcessW(string? applicationName, StringBuilder commandLine,
        nint processAttributes, nint threadAttributes, [MarshalAs(UnmanagedType.Bool)] bool inheritHandles,
        uint creationFlags, nint environment, string? currentDirectory, ref StartupInfo startupInfo,
        out ProcessInformation processInformation);

    [DllImport("kernel32.dll", EntryPoint = "CloseHandle", SetLastError = true, ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool CloseHandle(nint handle);
}
