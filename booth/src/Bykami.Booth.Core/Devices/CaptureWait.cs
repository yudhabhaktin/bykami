using System.Threading.Channels;

namespace Bykami.Booth.Core.Devices;

public static class CaptureWait
{
    public static async Task<Photo> NextAsync(ChannelReader<(string Name, Photo Photo)> arrivals,
        string session, CaptureOutcome outcome, CancellationToken ct)
    {
        string? expected = outcome switch
        {
            CaptureOutcome.Accepted accepted => accepted.ExpectedFileName,
            CaptureOutcome.Waiting => null,
            _ => throw new IOException("Capture refused")
        };
        while (true)
        {
            ct.ThrowIfCancellationRequested();
            var (name, photo) = await arrivals.ReadAsync(ct);
            if (photo.Session == session && (expected == null || name == expected)) return photo;
        }
    }
}
