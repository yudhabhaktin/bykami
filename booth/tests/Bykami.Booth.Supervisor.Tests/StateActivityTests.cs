using System.IO.Pipes;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Protocol;
using Bykami.Booth.Supervisor;
using Microsoft.Extensions.Logging.Abstractions;
using Xunit;
using Activity = Bykami.Booth.Core.Activity;

namespace Bykami.Booth.Supervisor.Tests;

public sealed class StateActivityTests
{
    private static async Task<(SupervisorState State, PipeConnection Connection, FakeClock Clock, IDisposable Cleanup)>
        CreateAsync(TimeSpan? statusTimeout = null)
    {
        var temp = new TempRoot();
        var clock = new FakeClock(new DateTimeOffset(2026, 12, 19, 16, 30, 0, TimeSpan.Zero));
        SupervisorOptions options = TestDefaults.Options(temp.Root, TestDefaults.PipeName(),
            statusTimeout: statusTimeout ?? TimeSpan.FromSeconds(30));
        var state = new SupervisorState(options, clock, NullLogger.Instance);
        string pipeName = TestDefaults.PipeName();
        var stream = new NamedPipeServerStream(pipeName, PipeDirection.InOut, 1, PipeTransmissionMode.Byte,
            PipeOptions.Asynchronous);
        var connection = new PipeConnection(stream, 4321, "/booth/versions/1.4.27/app/Bykami.Booth.App.exe");
        state.Attach(connection);
        return (state, connection, clock, new Cleanup(temp, connection));
    }

    private sealed class Cleanup(TempRoot temp, PipeConnection connection) : IDisposable
    {
        public void Dispose()
        {
            connection.DisposeAsync().AsTask().GetAwaiter().GetResult();
            temp.Dispose();
        }
    }

    [Fact]
    public async Task ActivityTracksAttractLiveSessionPrintAndUnresponsiveStates()
    {
        var (state, connection, clock, cleanup) = await CreateAsync();
        using (cleanup)
        {
            DateTimeOffset start = clock.GetUtcNow();
            state.HandleHello(connection, new HelloMessage { Version = "1.4.27", Pid = 4321 });
            Assert.Equal(1, state.AppHelloCount);
            Assert.Equal(4321, state.AppPid);
            Assert.False(state.IsAppReadyForVersion("1.4.27", start));

            state.HandleStatus(connection, TestDefaults.Status() with { State = BoothState.Idle });
            Activity idle = state.GetActivity(start);
            Assert.True(idle.AppResponding);
            Assert.False(idle.LiveSession);
            Assert.False(idle.PrintPending);
            Assert.False(idle.Capturing);
            Assert.Equal(TimeSpan.Zero, idle.Attract);
            Assert.True(state.IsAppReadyForVersion("1.4.27", start));
            Assert.False(state.IsAppReadyForVersion("1.4.28", start));

            Assert.Equal(TimeSpan.FromSeconds(20), state.GetActivity(start.AddSeconds(20)).Attract);
            Assert.Equal(TimeSpan.FromSeconds(30), state.GetActivity(start.AddSeconds(30)).Attract);

            clock.Advance(TimeSpan.FromSeconds(5));
            state.HandleStatus(connection, TestDefaults.Status() with
            {
                State = BoothState.Session,
                SessionId = "sess_1",
                LiveSince = start
            });
            Activity live = state.GetActivity(clock.GetUtcNow());
            Assert.True(live.AppResponding);
            Assert.True(live.LiveSession);
            Assert.True(live.Capturing);
            Assert.Equal(TimeSpan.Zero, live.Attract);
            Assert.False(state.IsAppReadyForVersion("1.4.27", clock.GetUtcNow()));

            state.HandleStatus(connection, TestDefaults.Status() with { State = BoothState.Printing });
            Activity printing = state.GetActivity(clock.GetUtcNow());
            Assert.True(printing.PrintPending);
            Assert.False(printing.Capturing);
            Assert.True(printing.AppResponding);

            state.HandleStatus(connection, TestDefaults.Status() with { State = BoothState.Idle });
            clock.Advance(TimeSpan.FromSeconds(10));
            Assert.Equal(TimeSpan.FromSeconds(10), state.GetActivity(clock.GetUtcNow()).Attract);
            state.HandleStatus(connection, TestDefaults.Status() with
            {
                State = BoothState.Idle,
                Outbox = new StatusOutbox { Outbox = 0, Uploads = 0, Print = 1 }
            });
            Assert.True(state.GetActivity(clock.GetUtcNow()).PrintPending);

            clock.Advance(TimeSpan.FromSeconds(31));
            Activity stale = state.GetActivity(clock.GetUtcNow());
            Assert.False(stale.AppResponding);
            Assert.Null(stale.LiveSession);
            Assert.Equal(TimeSpan.Zero, stale.Attract);
        }
    }

    [Fact]
    public async Task WatchdogKillAndHelloCountersFeedProbationAndUpdateStatusFeedsHeartbeat()
    {
        var (state, connection, clock, cleanup) = await CreateAsync();
        using (cleanup)
        {
            DateTimeOffset now = clock.GetUtcNow();
            state.HandleHello(connection, new HelloMessage { Version = "1.4.27", Pid = 4321 });
            state.HandleStatus(connection, TestDefaults.Status() with { State = BoothState.Idle });
            Assert.Equal(0, state.WatchdogKillCount);
            state.MarkWatchdogKilled(connection);
            Assert.Equal(1, state.WatchdogKillCount);
            Assert.False(state.GetActivity(now).AppResponding);

            state.HandleHello(connection, new HelloMessage { Version = "1.4.28", Pid = 4321 });
            Assert.Equal(2, state.AppHelloCount);
            state.HandleStatus(connection, TestDefaults.Status() with { State = BoothState.Idle });
            Assert.True(state.IsAppReadyForVersion("1.4.28", now));

            state.SetUpdateStatus("downloading", "1.4.29", "retrying");
            HeartbeatSnapshot snapshot = state.BuildHeartbeat(now, 10, "1.4.27", "unknown", "10.0.26100.0", 100);
            Assert.Equal("downloading", snapshot.Payload.Update.State);
            Assert.Equal("1.4.29", snapshot.Payload.Update.Target);
            Assert.Equal("retrying", snapshot.Payload.Update.Error);

            var release = new BoothRelease("1.4.30", "bWFu", "c2ln", ["https://example.test/file.zip"], true);
            var response = new HeartbeatResponse(
                now,
                30,
                "1.4.28",
                new BoothInfo("bth_01", "Jajag", "lantai 1",
                    new BoothOutlet("out_1", "jajag", "Asia/Jakarta", "Jajag", "Jl", -7.8, 110.4, true)),
                43,
                release,
                [],
                []);
            state.ApplyHeartbeatResponse(response, now);
            Assert.Same(release, state.DesiredRelease);
            Assert.Equal("1.4.30", state.DesiredRelease!.Version);
            Assert.Equal("1.4.28", state.LastMinimumVersion);
            Assert.Equal(43, state.KnownConfigVersion);
        }
    }
}
