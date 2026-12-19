using System.Threading.Channels;

namespace Bykami.Booth.Core.Devices;

// One pump per capture screen. Slow preview decoding never backs up the camera.
public sealed class LiveView
{
    private readonly Channel<LiveFrame> preview = Channel.CreateBounded<LiveFrame>(
        new BoundedChannelOptions(1) { FullMode = BoundedChannelFullMode.DropOldest });
    private readonly object gate = new();
    private event Action<LiveFrame>? sample;
    private readonly TaskCompletionSource ended = new(TaskCreationOptions.RunContinuationsAsynchronously);

    public ChannelReader<LiveFrame> Preview => preview.Reader;

    public async Task PumpAsync(IAsyncEnumerable<LiveFrame> source, CancellationToken ct)
    {
        try
        {
            await foreach (var frame in source.WithCancellation(ct).ConfigureAwait(false))
            {
                // Drivers may reuse the buffer on the next MoveNext.
                var copy = frame with { Jpeg = frame.Jpeg.ToArray() };
                lock (gate) sample?.Invoke(copy);
                preview.Writer.TryWrite(copy);
            }
        }
        finally
        {
            preview.Writer.TryComplete();
            ended.TrySetResult();
        }
    }

    public async Task<List<LiveFrame>> RecordAsync(DateTimeOffset trigger, CancellationToken ct)
    {
        var frames = new List<LiveFrame>(100);
        int last = -1;
        void Take(LiveFrame frame)
        {
            var elapsed = frame.Timestamp - trigger;
            if (elapsed < TimeSpan.Zero || elapsed >= TimeSpan.FromSeconds(5)) return;
            int slot = (int)(elapsed.Ticks / (TimeSpan.TicksPerSecond / 20));
            if (slot <= last) return;
            last = slot;
            frames.Add(frame);
        }

        lock (gate) sample += Take;
        try { await ended.Task.WaitAsync(TimeSpan.FromSeconds(5), ct).ConfigureAwait(false); }
        catch (TimeoutException) { }
        catch (OperationCanceledException) when (ct.IsCancellationRequested) { }
        finally { lock (gate) sample -= Take; }
        return frames;
    }
}
