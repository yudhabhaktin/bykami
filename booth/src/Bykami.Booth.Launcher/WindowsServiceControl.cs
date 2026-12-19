using System.ComponentModel;
using System.Runtime.InteropServices;

namespace Bykami.Booth.Launcher;

internal static class WindowsServiceControl
{
    private const uint ScManagerConnect = 0x0001;
    private const uint ServiceQueryStatus = 0x0004;
    private const uint ServiceChangeConfig = 0x0002;
    private const uint ServiceStart = 0x0010;
    private const uint ServiceNoChange = 0xFFFFFFFF;
    private const uint ServiceRunning = 0x00000004;
    private const int ErrorServiceAlreadyRunning = 1056;

    public static void SetBinaryPathAndStart(string serviceName, string binaryPath)
    {
        if (!OperatingSystem.IsWindows())
            throw new PlatformNotSupportedException("Windows service control is only available on Windows.");
        nint manager = OpenSCManagerW(null, null, ScManagerConnect);
        if (manager == 0) throw Win32Error("OpenSCManager");
        try
        {
            nint service = OpenServiceW(manager, serviceName,
                ServiceQueryStatus | ServiceChangeConfig | ServiceStart);
            if (service == 0) throw Win32Error($"OpenService({serviceName})");
            try
            {
                string quotedPath = "\"" + binaryPath + "\"";
                if (!ChangeServiceConfigW(service, ServiceNoChange, ServiceNoChange, ServiceNoChange,
                        quotedPath, null, out _, null, null, null, null))
                    throw Win32Error($"ChangeServiceConfig({serviceName})");
                if (!QueryServiceStatus(service, out ServiceStatus status))
                    throw Win32Error($"QueryServiceStatus({serviceName})");
                if (status.CurrentState != ServiceRunning && !StartServiceW(service, 0, 0))
                {
                    int error = Marshal.GetLastWin32Error();
                    if (error != ErrorServiceAlreadyRunning)
                        throw Win32Error($"StartService({serviceName})", error);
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

    [DllImport("advapi32.dll", EntryPoint = "StartServiceW", CharSet = CharSet.Unicode, SetLastError = true,
        ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool StartServiceW(nint service, uint numServiceArgs, nint serviceArgVectors);

    [DllImport("advapi32.dll", EntryPoint = "CloseServiceHandle", SetLastError = true, ExactSpelling = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool CloseServiceHandle(nint serviceHandle);
}
