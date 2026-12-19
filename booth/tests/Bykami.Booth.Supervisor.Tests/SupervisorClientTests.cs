using System.Net;
using Bykami.Booth.Core.Protocol;
using Bykami.Booth.Supervisor;
using Xunit;

namespace Bykami.Booth.Supervisor.Tests;

public sealed class SupervisorClientTests
{
    private sealed class MessageSink
    {
        private readonly object gate = new();
        private readonly List<PipeMessage> items = [];

        public void Add(PipeMessage message)
        {
            lock (gate) items.Add(message);
        }

        public async Task<T> WaitFor<T>(TimeSpan timeout) where T : PipeMessage
        {
            DateTime deadline = DateTime.UtcNow + timeout;
            while (true)
            {
                lock (gate)
                {
                    int index = items.FindIndex(item => item is T);
                    if (index >= 0)
                    {
                        var found = (T)items[index];
                        items.RemoveAt(index);
                        return found;
                    }
                }
                if (DateTime.UtcNow >= deadline)
                    throw new TimeoutException($"Timed out waiting for {typeof(T).Name}");
                await Task.Delay(10);
            }
        }
    }

    [Fact]
    public async Task ConnectsSendsHelloStatusAndHandlesEnrollResultAndServerMessages()
    {
        using var temp = new TempRoot();
        string pipeName = TestDefaults.PipeName();
        var store = new FakeCredentialStore();
        var handler = new FakeApiHandler(request =>
        {
            if (request.PathAndQuery.StartsWith("/v1/booth/enroll", StringComparison.Ordinal))
                return ApiFixtures.Json(ApiFixtures.EnrollSuccess);
            if (request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal))
                return ApiFixtures.Json(ApiFixtures.Heartbeat(configVersion: 44, releaseVersion: "1.4.28",
                    commandsJson: "[" + ApiFixtures.Command("cmd_client", "reload_config") + "]"));
            return ApiFixtures.Json("""{"error":"unexpected"}""", HttpStatusCode.NotFound);
        });
        var engine = new SupervisorEngine(TestDefaults.Options(temp.Root, pipeName), store, handler);
        await engine.StartAsync(CancellationToken.None);
        var sink = new MessageSink();
        var connected = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var client = new SupervisorClient(pipeName, "1.4.27", Environment.ProcessId,
            connectTimeout: TimeSpan.FromSeconds(2),
            initialRetry: TimeSpan.FromMilliseconds(20),
            maxRetry: TimeSpan.FromMilliseconds(100));
        client.ConnectionChanged += value => { if (value) connected.TrySetResult(); };
        client.MessageReceived += sink.Add;
        try
        {
            client.Start();
            await connected.Task.WaitAsync(TimeSpan.FromSeconds(5), TestContext.Current.CancellationToken);
            Assert.True(client.Connected);
            await engine.WaitForProcessedAsync(1, TimeSpan.FromSeconds(5));
            Assert.True(await client.SendAsync(TestDefaults.Status(43), TestContext.Current.CancellationToken));
            await engine.WaitForProcessedAsync(2, TimeSpan.FromSeconds(5));

            Assert.True(await client.SendAsync(new EnrollMessage { Code = "ABCDEFGH" }, TestContext.Current.CancellationToken));
            var enrolled = await sink.WaitFor<EnrollResultMessage>(TimeSpan.FromSeconds(5));
            Assert.True(enrolled.Ok);
            Assert.Equal("bth_01", enrolled.BoothId);
            Assert.NotNull(enrolled.Outlet);
            Assert.Equal("jajag", enrolled.Outlet!.Code);
            Assert.Equal("Asia/Jakarta", enrolled.Outlet.Timezone);
            Assert.Equal(1, store.SaveCount);

            var config = await sink.WaitFor<ConfigAvailableMessage>(TimeSpan.FromSeconds(5));
            Assert.Equal(44, config.Version);
            var update = await sink.WaitFor<UpdateStatusMessage>(TimeSpan.FromSeconds(5));
            Assert.Equal("available", update.State);
            Assert.Equal("1.4.28", update.Target);
            var command = await sink.WaitFor<CommandMessage>(TimeSpan.FromSeconds(5));
            Assert.Equal("cmd_client", command.Id);
            Assert.Equal("reload_config", command.Kind);

            Assert.True(await client.SendAsync(new AckMessage
            {
                Id = "cmd_client",
                Status = AckStatus.Done,
                Detail = "ok"
            }, TestContext.Current.CancellationToken));
            await engine.WaitForProcessedAsync(4, TimeSpan.FromSeconds(5));
        }
        finally
        {
            await client.DisposeAsync();
            await engine.StopAsync(CancellationToken.None);
        }
    }

    [Fact]
    public async Task ConnectionChangedFiresTrueThenFalseOnServerStop()
    {
        using var temp = new TempRoot();
        string pipeName = TestDefaults.PipeName();
        var store = new FakeCredentialStore();
        var handler = new FakeApiHandler(_ => ApiFixtures.Json(ApiFixtures.Heartbeat(releaseVersion: null)));
        var engine = new SupervisorEngine(TestDefaults.Options(temp.Root, pipeName), store, handler);
        await engine.StartAsync(CancellationToken.None);
        var events = new List<bool>();
        var connected = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var disconnected = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var client = new SupervisorClient(pipeName, "1.4.27", Environment.ProcessId,
            connectTimeout: TimeSpan.FromSeconds(2),
            initialRetry: TimeSpan.FromMilliseconds(20),
            maxRetry: TimeSpan.FromMilliseconds(100));
        client.ConnectionChanged += value =>
        {
            lock (events) events.Add(value);
            if (value) connected.TrySetResult();
            else disconnected.TrySetResult();
        };
        try
        {
            client.Start();
            await connected.Task.WaitAsync(TimeSpan.FromSeconds(5), TestContext.Current.CancellationToken);
            Assert.True(client.Connected);
            var stop = engine.StopAsync(CancellationToken.None);
            await disconnected.Task.WaitAsync(TimeSpan.FromSeconds(10), TestContext.Current.CancellationToken);
            Assert.False(client.Connected);
            await stop;
            lock (events)
            {
                Assert.Equal([true, false], events);
            }
        }
        finally
        {
            await client.DisposeAsync();
            await engine.StopAsync(CancellationToken.None);
        }
    }
}
