using System.ComponentModel;
using System.IO.Pipes;
using System.Runtime.InteropServices;
using System.Security.AccessControl;
using System.Security.Principal;
using System.Text;
using Bykami.Booth.Core.Protocol;
using Microsoft.Extensions.Logging;
using Microsoft.Win32.SafeHandles;

namespace Bykami.Booth.Supervisor;

internal sealed class PipeConnection : IAsyncDisposable
{
    private readonly NamedPipeServerStream stream;
    private readonly SemaphoreSlim writeGate = new(1, 1);
    private readonly TaskCompletionSource closed = new(TaskCreationOptions.RunContinuationsAsynchronously);

    public PipeConnection(NamedPipeServerStream stream, int processId, string imagePath)
    {
        this.stream = stream;
        ProcessId = processId;
        ImagePath = imagePath;
    }

    public int ProcessId { get; }
    public string ImagePath { get; }
    public Task Closed => closed.Task;
    public bool IsClosed => closed.Task.IsCompleted;

    public async Task<bool> SendAsync(PipeMessage message, CancellationToken cancellationToken)
    {
        byte[] bytes = Encoding.UTF8.GetBytes(PipeMessageCodec.SerializeLine(message));
        await writeGate.WaitAsync(cancellationToken);
        try
        {
            if (!stream.IsConnected) return false;
            await stream.WriteAsync(bytes, cancellationToken);
            await stream.FlushAsync(cancellationToken);
            return true;
        }
        catch (OperationCanceledException)
        {
            throw;
        }
        catch (Exception error) when (error is IOException or ObjectDisposedException or InvalidOperationException)
        {
            return false;
        }
        finally
        {
            writeGate.Release();
        }
    }

    public void MarkClosed() => closed.TrySetResult();

    public async ValueTask DisposeAsync()
    {
        MarkClosed();
        try
        {
            await stream.DisposeAsync();
        }
        catch (Exception error) when (error is IOException or ObjectDisposedException)
        {
        }
    }
}

internal static class PipeSecurityFactory
{
    public static PipeSecurity Create()
    {
        var security = new PipeSecurity();
        var network = new SecurityIdentifier(WellKnownSidType.NetworkSid, null);
        var system = new SecurityIdentifier(WellKnownSidType.LocalSystemSid, null);
        var administrators = new SecurityIdentifier(WellKnownSidType.BuiltinAdministratorsSid, null);
        var users = new SecurityIdentifier(WellKnownSidType.BuiltinUsersSid, null);
        security.AddAccessRule(new PipeAccessRule(network, PipeAccessRights.FullControl, AccessControlType.Deny));
        security.AddAccessRule(new PipeAccessRule(system, PipeAccessRights.FullControl, AccessControlType.Allow));
        security.AddAccessRule(new PipeAccessRule(administrators, PipeAccessRights.FullControl, AccessControlType.Allow));
        security.AddAccessRule(new PipeAccessRule(users, PipeAccessRights.ReadWrite, AccessControlType.Allow));
        return security;
    }
}

internal static class ClientProcess
{
    private const uint ProcessQueryLimitedInformation = 0x1000;
    private const int ErrorInsufficientBuffer = 122;

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetNamedPipeClientProcessId(SafePipeHandle pipe, out uint clientProcessId);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern nint OpenProcess(uint desiredAccess, bool inheritHandle, uint processId);

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    private static extern bool QueryFullProcessImageNameW(nint process, uint flags, StringBuilder exeName, ref int size);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool CloseHandle(nint handle);

    public static bool TryGet(SafePipeHandle pipe, out int pid, out string imagePath, out string error)
    {
        pid = 0;
        imagePath = "";
        error = "";
        if (!OperatingSystem.IsWindows())
        {
            error = "not running on Windows";
            return false;
        }
        if (!GetNamedPipeClientProcessId(pipe, out uint clientPid))
        {
            error = new Win32Exception(Marshal.GetLastWin32Error()).Message;
            return false;
        }
        if (clientPid == 0 || clientPid > int.MaxValue)
        {
            error = "invalid client process id";
            return false;
        }
        nint process = OpenProcess(ProcessQueryLimitedInformation, false, clientPid);
        if (process == 0)
        {
            error = new Win32Exception(Marshal.GetLastWin32Error()).Message;
            return false;
        }
        try
        {
            var buffer = new StringBuilder(1024);
            int capacity = buffer.Capacity;
            while (!QueryFullProcessImageNameW(process, 0, buffer, ref capacity))
            {
                int code = Marshal.GetLastWin32Error();
                if (code == ErrorInsufficientBuffer && capacity > buffer.Capacity && capacity <= 32768)
                {
                    buffer = new StringBuilder(capacity);
                    continue;
                }
                error = new Win32Exception(code).Message;
                return false;
            }
            pid = (int)clientPid;
            imagePath = buffer.ToString();
            return !string.IsNullOrWhiteSpace(imagePath);
        }
        finally
        {
            CloseHandle(process);
        }
    }

    public static bool IsUnderRoot(string imagePath, string root)
    {
        try
        {
            string image = Path.GetFullPath(imagePath);
            string normalizedRoot = Path.TrimEndingDirectorySeparator(Path.GetFullPath(root));
            string prefix = normalizedRoot + Path.DirectorySeparatorChar;
            StringComparison comparison = OperatingSystem.IsWindows()
                ? StringComparison.OrdinalIgnoreCase
                : StringComparison.Ordinal;
            return image.StartsWith(prefix, comparison);
        }
        catch (Exception error) when (error is ArgumentException or NotSupportedException or PathTooLongException)
        {
            return false;
        }
    }
}

internal sealed class PipeServer
{
    private const int MaxLineLength = 2 * 1024 * 1024;
    private readonly SupervisorOptions options;
    private readonly SupervisorState state;
    private readonly Func<PipeConnection, PipeMessage, Task> onMessage;
    private readonly ILogger logger;

    public PipeServer(SupervisorOptions options, SupervisorState state,
        Func<PipeConnection, PipeMessage, Task> onMessage, ILogger logger)
    {
        this.options = options;
        this.state = state;
        this.onMessage = onMessage;
        this.logger = logger;
    }

    public async Task RunAsync(CancellationToken cancellationToken)
    {
        while (!cancellationToken.IsCancellationRequested)
        {
            NamedPipeServerStream? stream = null;
            PipeConnection? connection = null;
            CancellationTokenRegistration registration = default;
            try
            {
                stream = CreateServerStream();
                await stream.WaitForConnectionAsync(cancellationToken);

                int pid;
                string image;
                if (OperatingSystem.IsWindows())
                {
                    if (!ClientProcess.TryGet(stream.SafePipeHandle, out pid, out image, out string reason))
                    {
                        logger.LogWarning("Rejected pipe client: could not read client image path ({Error})", reason);
                        continue;
                    }
                    string allowedRoot = options.ResolveAllowedClientRoot();
                    if (!ClientProcess.IsUnderRoot(image, allowedRoot))
                    {
                        logger.LogWarning("Rejected pipe client pid {Pid}: image {Image} is outside {Root}", pid, image, allowedRoot);
                        continue;
                    }
                }
                else
                {
                    pid = 0;
                    image = "(non-Windows)";
                }

                logger.LogInformation("Pipe client connected: pid {Pid}, image {Image}", pid, image);
                var owned = stream;
                connection = new PipeConnection(owned, pid, image);
                stream = null;
                registration = cancellationToken.Register(static target =>
                {
                    try { ((NamedPipeServerStream)target!).Dispose(); } catch (ObjectDisposedException) { }
                }, owned);

                state.Attach(connection);
                using var reader = new StreamReader(owned, new UTF8Encoding(false), detectEncodingFromByteOrderMarks: false,
                    bufferSize: 4096, leaveOpen: true);
                while (!cancellationToken.IsCancellationRequested)
                {
                    string? line;
                    try
                    {
                        line = await reader.ReadLineAsync(cancellationToken);
                    }
                    catch (Exception error) when (error is IOException or ObjectDisposedException)
                    {
                        break;
                    }
                    if (line is null) break;
                    if (line.Length > MaxLineLength)
                    {
                        logger.LogWarning("Ignored oversized pipe line ({Length} chars)", line.Length);
                        continue;
                    }
                    if (!PipeMessageCodec.TryParse(line, out var message))
                    {
                        logger.LogWarning("Ignored malformed pipe line ({Length} chars)", line.Length);
                        continue;
                    }
                    try
                    {
                        await onMessage(connection, message);
                    }
                    catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
                    {
                        break;
                    }
                    catch (Exception error)
                    {
                        logger.LogError(error, "Pipe message handler failed for {Type}", message.GetType().Name);
                    }
                }
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
                break;
            }
            catch (Exception error)
            {
                logger.LogError(error, "Named pipe server loop error");
                try
                {
                    await Task.Delay(TimeSpan.FromMilliseconds(250), cancellationToken);
                }
                catch (OperationCanceledException)
                {
                    break;
                }
            }
            finally
            {
                registration.Dispose();
                if (connection is not null)
                {
                    connection.MarkClosed();
                    await connection.DisposeAsync();
                    state.Detach(connection);
                }
                if (stream is not null)
                {
                    try { await stream.DisposeAsync(); }
                    catch (Exception error) when (error is IOException or ObjectDisposedException) { }
                }
            }
        }
    }

    private NamedPipeServerStream CreateServerStream()
    {
        if (!OperatingSystem.IsWindows())
            return new NamedPipeServerStream(options.PipeName, PipeDirection.InOut, 1, PipeTransmissionMode.Byte,
                PipeOptions.Asynchronous, 64 * 1024, 64 * 1024);
        return NamedPipeServerStreamAcl.Create(
            options.PipeName,
            PipeDirection.InOut,
            maxNumberOfServerInstances: 1,
            PipeTransmissionMode.Byte,
            PipeOptions.Asynchronous,
            64 * 1024,
            64 * 1024,
            PipeSecurityFactory.Create());
    }
}
