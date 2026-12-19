using System.IO.Pipes;
using System.Text;

namespace Bykami.Booth.Core.Protocol;

/// <summary>
/// Portable client for the single <c>bykami-booth</c> named pipe. The App is
/// the client and the Supervisor is the server. Connections are retried with
/// exponential backoff; <c>hello</c> is written before the connection is
/// announced so callers can immediately send <c>status</c>. Events are raised
/// on the transport task; callers marshal them to their UI dispatcher.
/// </summary>
public sealed class SupervisorClient : IAsyncDisposable
{
    public const string DefaultPipeName = "bykami-booth";

    private readonly string pipeName;
    private readonly string version;
    private readonly int pid;
    private readonly TimeSpan connectTimeout;
    private readonly TimeSpan initialRetry;
    private readonly TimeSpan maxRetry;
    private readonly SemaphoreSlim writeGate = new(1, 1);
    private readonly CancellationTokenSource stopping = new();
    private NamedPipeClientStream? stream;
    private Task? loop;
    private int connected;
    private int started;

    public SupervisorClient(string pipeName, string version, int pid,
        TimeSpan? connectTimeout = null, TimeSpan? initialRetry = null, TimeSpan? maxRetry = null)
    {
        if (string.IsNullOrWhiteSpace(pipeName)) throw new ArgumentException("Pipe name is required.", nameof(pipeName));
        if (string.IsNullOrWhiteSpace(version)) throw new ArgumentException("Version is required.", nameof(version));
        if (pid <= 0) throw new ArgumentOutOfRangeException(nameof(pid));
        this.pipeName = pipeName;
        this.version = version;
        this.pid = pid;
        this.connectTimeout = connectTimeout ?? TimeSpan.FromSeconds(2);
        this.initialRetry = initialRetry ?? TimeSpan.FromSeconds(1);
        this.maxRetry = maxRetry ?? TimeSpan.FromSeconds(10);
        if (this.connectTimeout <= TimeSpan.Zero || this.initialRetry <= TimeSpan.Zero ||
            this.maxRetry < this.initialRetry)
            throw new ArgumentOutOfRangeException(nameof(connectTimeout));
    }

    public bool Connected => Volatile.Read(ref connected) == 1;

    /// <summary>Raised after hello is sent (true) and after the pipe drops (false).</summary>
    public event Action<bool>? ConnectionChanged;

    /// <summary>Raised for each valid message read from the Supervisor.</summary>
    public event Action<PipeMessage>? MessageReceived;

    public void Start()
    {
        if (Interlocked.Exchange(ref started, 1) == 1) return;
        loop = Task.Run(() => RunAsync(stopping.Token));
    }

    public async Task<bool> SendAsync(PipeMessage message, CancellationToken cancellationToken = default)
    {
        ArgumentNullException.ThrowIfNull(message);
        if (!Connected) return false;
        NamedPipeClientStream? target = Volatile.Read(ref stream);
        if (target is null) return false;
        await writeGate.WaitAsync(cancellationToken);
        try
        {
            if (!Connected || !ReferenceEquals(Volatile.Read(ref stream), target)) return false;
            await WriteLineAsync(target, message, cancellationToken);
            return true;
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception error) when (error is IOException or ObjectDisposedException or InvalidOperationException)
        {
            try { target.Dispose(); } catch (ObjectDisposedException) { }
            return false;
        }
        finally
        {
            writeGate.Release();
        }
    }

    private async Task RunAsync(CancellationToken cancellationToken)
    {
        TimeSpan delay = initialRetry;
        while (!cancellationToken.IsCancellationRequested)
        {
            NamedPipeClientStream? candidate = null;
            bool announced = false;
            try
            {
                candidate = new NamedPipeClientStream(".", pipeName, PipeDirection.InOut, PipeOptions.Asynchronous);
                await candidate.ConnectAsync((int)Math.Max(1, connectTimeout.TotalMilliseconds), cancellationToken);
                Volatile.Write(ref stream, candidate);
                await WriteLineAsync(candidate, new HelloMessage { Version = version, Pid = pid }, cancellationToken);
                Volatile.Write(ref connected, 1);
                announced = true;
                RaiseConnection(true);
                delay = initialRetry;

                using var reader = new StreamReader(candidate, new UTF8Encoding(false),
                    detectEncodingFromByteOrderMarks: false, bufferSize: 4096, leaveOpen: true);
                while (!cancellationToken.IsCancellationRequested)
                {
                    string? line;
                    try
                    {
                        line = await reader.ReadLineAsync(cancellationToken);
                    }
                    catch (IOException)
                    {
                        break;
                    }
                    if (line is null) break;
                    if (!PipeMessageCodec.TryParse(line, out var message)) continue;
                    try { MessageReceived?.Invoke(message); }
                    catch (Exception)
                    {
                        // A handler failure must never tear down the pipe loop.
                    }
                }
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
                break;
            }
            catch (Exception error) when (error is IOException or TimeoutException or UnauthorizedAccessException
                or InvalidOperationException or ObjectDisposedException or OperationCanceledException)
            {
                // Supervisor absent or pipe broken; retry with backoff.
            }
            finally
            {
                NamedPipeClientStream? current = Interlocked.CompareExchange(ref stream, null, candidate);
                candidate?.Dispose();
                if (announced || Connected)
                {
                    Volatile.Write(ref connected, 0);
                    if (announced) RaiseConnection(false);
                }
                else
                {
                    Volatile.Write(ref connected, 0);
                }
                if (current is not null && !ReferenceEquals(current, candidate))
                {
                    try { current.Dispose(); } catch (ObjectDisposedException) { }
                }
            }
            if (cancellationToken.IsCancellationRequested) break;
            try
            {
                await Task.Delay(delay, cancellationToken);
            }
            catch (OperationCanceledException)
            {
                break;
            }
            delay = TimeSpan.FromMilliseconds(Math.Min(maxRetry.TotalMilliseconds, delay.TotalMilliseconds * 2));
        }
    }

    private async Task WriteLineAsync(Stream target, PipeMessage message, CancellationToken cancellationToken)
    {
        byte[] bytes = Encoding.UTF8.GetBytes(PipeMessageCodec.SerializeLine(message));
        await target.WriteAsync(bytes, cancellationToken);
        await target.FlushAsync(cancellationToken);
    }

    private void RaiseConnection(bool value)
    {
        try { ConnectionChanged?.Invoke(value); }
        catch (Exception)
        {
        }
    }

    public async ValueTask DisposeAsync()
    {
        stopping.Cancel();
        NamedPipeClientStream? current = Interlocked.Exchange(ref stream, null);
        if (current is not null)
        {
            try { current.Dispose(); } catch (ObjectDisposedException) { }
        }
        if (loop is not null)
        {
            try { await loop.ConfigureAwait(false); }
            catch (OperationCanceledException) { }
        }
        Volatile.Write(ref connected, 0);
        stopping.Dispose();
        writeGate.Dispose();
    }
}
