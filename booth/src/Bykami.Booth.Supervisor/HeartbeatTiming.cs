namespace Bykami.Booth.Supervisor;

public static class HeartbeatTiming
{
    public static TimeSpan NextDelay(int consecutiveFailures, TimeSpan responseInterval,
        SupervisorOptions options, Random? random = null)
    {
        ArgumentNullException.ThrowIfNull(options);
        if (consecutiveFailures >= options.HeartbeatFailureThreshold)
            return options.HeartbeatFailureBackoff;
        TimeSpan interval = responseInterval > TimeSpan.Zero ? responseInterval : options.HeartbeatDefaultInterval;
        return Jitter(interval, options, random);
    }

    public static TimeSpan Jitter(TimeSpan interval, SupervisorOptions options, Random? random = null)
    {
        ArgumentNullException.ThrowIfNull(options);
        if (options.ApplyJitter is { } apply)
        {
            TimeSpan custom = apply(interval);
            return custom < TimeSpan.Zero ? TimeSpan.Zero : custom;
        }
        if (options.HeartbeatJitter <= TimeSpan.Zero) return interval;
        int maximum = (int)Math.Clamp(options.HeartbeatJitter.TotalMilliseconds, 0, int.MaxValue);
        int offset = (random ?? Random.Shared).Next(-maximum, maximum + 1);
        TimeSpan jittered = interval + TimeSpan.FromMilliseconds(offset);
        TimeSpan floor = interval >= TimeSpan.FromSeconds(1) ? TimeSpan.FromSeconds(1) : TimeSpan.Zero;
        return jittered < floor ? floor : jittered;
    }
}
