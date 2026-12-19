using System.Diagnostics;
using System.Net;
using System.Text.Json.Nodes;
using Bykami.Booth.Core.Protocol;
using Bykami.Booth.Supervisor;
using Xunit;

namespace Bykami.Booth.Supervisor.Tests;

public sealed class SupervisorPipeTests
{
    private static async Task SendProcessedAsync(SupervisorEngine engine, PipeTestClient client, PipeMessage message)
    {
        int before = engine.ProcessedMessages;
        await client.SendAsync(message);
        await engine.WaitForProcessedAsync(before + 1, TimeSpan.FromSeconds(5));
    }

    [Fact]
    public async Task EnrollStatusHeartbeatAckAndRelayFlow()
    {
        using var temp = new TempRoot();
        string pipeName = TestDefaults.PipeName();
        var store = new FakeCredentialStore();
        int heartbeats = 0;
        var handler = new FakeApiHandler(request =>
        {
            if (request.PathAndQuery.StartsWith("/v1/booth/enroll", StringComparison.Ordinal))
                return ApiFixtures.Json(ApiFixtures.EnrollSuccess);
            if (request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal))
            {
                Interlocked.Increment(ref heartbeats);
                string commands = "[" + ApiFixtures.Command("cmd_1", "reload_config", """{"force":false}""") + "]";
                return ApiFixtures.Json(ApiFixtures.Heartbeat(configVersion: 44, releaseVersion: "1.4.28",
                    commandsJson: commands));
            }
            return ApiFixtures.Json("""{"error":"unexpected"}""", HttpStatusCode.NotFound);
        });
        // This test is about the pipe, not the updater: keep the updater fail-closed
        // so the fake release in the heartbeat fixture is not verified against the real key.
        var engine = new SupervisorEngine(TestDefaults.Options(temp.Root, pipeName), store, handler,
            updaterDependencies: new UpdaterDependencies { ReleasePublicKeyPem = "" });
        await engine.StartAsync(CancellationToken.None);
        PipeTestClient? client = null;
        try
        {
            client = await PipeTestClient.ConnectAsync(pipeName);
            await client.SendRawAsync("not json\n");
            await client.SendRawAsync("{\"t\":\"unknown\"}\n");
            await client.SendRawAsync("\n");
            await SendProcessedAsync(engine, client, new HelloMessage { Version = "1.4.27", Pid = Environment.ProcessId });
            await SendProcessedAsync(engine, client, TestDefaults.Status(43));
            await SendProcessedAsync(engine, client, new EnrollMessage { Code = "ABCDEFGH" });

            var enrolled = await client.WaitForAsync<EnrollResultMessage>();
            Assert.True(enrolled.Ok);
            Assert.Equal("bth_01", enrolled.BoothId);
            Assert.NotNull(enrolled.Outlet);
            Assert.Equal("out_1", enrolled.Outlet!.Id);
            Assert.Equal("jajag", enrolled.Outlet.Code);
            Assert.Equal("Asia/Jakarta", enrolled.Outlet.Timezone);
            Assert.Null(enrolled.Error);

            Assert.Equal(1, store.SaveCount);
            var stored = store.Current;
            Assert.NotNull(stored);
            Assert.Equal("bth_01", stored!.BoothId);
            Assert.Equal("tok_enrolled", stored.Token);
            Assert.Equal("out_1", stored.Outlet.Id);
            Assert.Equal("jajag", stored.Outlet.Code);
            Assert.Equal("Asia/Jakarta", stored.Outlet.Timezone);
            Assert.InRange(stored.EnrolledAt, DateTimeOffset.UtcNow.AddMinutes(-1), DateTimeOffset.UtcNow.AddMinutes(1));

            CapturedRequest enroll = await handler.WaitForRequestAsync(
                request => request.PathAndQuery.StartsWith("/v1/booth/enroll", StringComparison.Ordinal));
            Assert.Equal("POST", enroll.Method);
            Assert.False(enroll.HasHeader("Authorization"));
            Assert.Equal("1.4.27", enroll.Header("Bykami-Booth-Version"));
            Assert.Equal("supervisor", enroll.Header("Bykami-Booth-Component"));
            Assert.Equal("bykami-booth/1.4.27", enroll.Header("User-Agent"));
            Assert.StartsWith("enroll-", enroll.Header("Idempotency-Key"));
            JsonNode enrollBody = enroll.Json();
            Assert.Equal("ABCDEFGH", enrollBody["code"]!.GetValue<string>());
            Assert.Equal("booth-pc-1", enrollBody["machine"]!["name"]!.GetValue<string>());
            Assert.Equal("10.0.26100.0", enrollBody["machine"]!["windows_build"]!.GetValue<string>());
            Assert.Equal("machine-fingerprint", enrollBody["machine"]!["fingerprint"]!.GetValue<string>());

            CapturedRequest first = await handler.WaitForRequestAsync(
                request => request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal));
            Assert.Equal("POST", first.Method);
            Assert.Equal("Bearer tok_enrolled", first.Header("Authorization"));
            Assert.Equal("1.4.27", first.Header("Bykami-Booth-Version"));
            Assert.Equal("supervisor", first.Header("Bykami-Booth-Component"));
            Assert.Equal("bykami-booth/1.4.27", first.Header("User-Agent"));
            JsonNode payload = first.Json();
            Assert.Equal("1.4.27", payload["versions"]!["app"]!.GetValue<string>());
            Assert.Equal("1.4.27", payload["versions"]!["supervisor"]!.GetValue<string>());
            Assert.Equal("unknown", payload["versions"]!["launcher"]!.GetValue<string>());
            Assert.Equal("10.0.26100.0", payload["versions"]!["windows"]!.GetValue<string>());
            Assert.Empty(payload["versions"]!["vendor"]!.AsObject());
            Assert.Equal("idle", payload["app"]!["state"]!.GetValue<string>());
            Assert.Null(payload["app"]!["session_id"]);
            Assert.NotNull(payload["app"]!["last_status_at"]!.GetValue<string>());
            Assert.Equal("idle", payload["update"]!["state"]!.GetValue<string>());
            Assert.Null(payload["update"]!["target"]);
            Assert.Equal(43, payload["config"]!["applied_version"]!.GetValue<int>());
            Assert.Null(payload["config"]!["pending_version"]);
            JsonArray devices = payload["devices"]!.AsArray();
            Assert.Equal(2, devices.Count);
            Assert.Equal("camera", devices[0]!["role"]!.GetValue<string>());
            Assert.Equal("canon-edsdk", devices[0]!["driver"]!.GetValue<string>());
            Assert.Equal("Canon EOS 200D", devices[0]!["model"]!.GetValue<string>());
            Assert.Equal("ok", devices[0]!["health"]!.GetValue<string>());
            Assert.Equal("printer", devices[1]!["role"]!.GetValue<string>());
            Assert.Equal("degraded", devices[1]!["health"]!.GetValue<string>());
            Assert.Equal("paper_low", devices[1]!["code"]!.GetValue<string>());
            Assert.True(devices[1]!["local_override"]!.GetValue<bool>());
            Assert.Equal(312, payload["media"]!["sheets_remaining"]!.GetValue<int>());
            Assert.False(payload["media"]!["low"]!.GetValue<bool>());
            Assert.Equal(0, payload["queues"]!["outbox"]!.GetValue<int>());
            Assert.Equal(3, payload["queues"]!["uploads"]!.GetValue<int>());
            Assert.Equal(0, payload["queues"]!["print"]!.GetValue<int>());
            Assert.Equal(120, payload["disk_free_gb"]!.GetValue<long>());
            Assert.Equal("sha256:abc", payload["inventory_hash"]!.GetValue<string>());
            Assert.Single(payload["inventory"]!.AsArray());
            Assert.Empty(payload["acks"]!.AsArray());

            var update = await client.WaitForAsync<UpdateStatusMessage>();
            Assert.Equal("available", update.State);
            Assert.Equal("1.4.28", update.Target);
            var config = await client.WaitForAsync<ConfigAvailableMessage>();
            Assert.Equal(44, config.Version);
            var command = await client.WaitForAsync<CommandMessage>();
            Assert.Equal("cmd_1", command.Id);
            Assert.Equal("reload_config", command.Kind);
            Assert.False(command.Args.GetProperty("force").GetBoolean());

            await SendProcessedAsync(engine, client, new AckMessage { Id = "cmd_1", Status = AckStatus.Done, Detail = "ok" });
            engine.RequestHeartbeat();
            CapturedRequest second = await handler.WaitForRequestAsync(
                request => request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal), 2);
            JsonNode secondPayload = second.Json();
            Assert.Equal(43, secondPayload["config"]!["applied_version"]!.GetValue<int>());
            Assert.Equal(44, secondPayload["config"]!["pending_version"]!.GetValue<int>());
            JsonArray acks = secondPayload["acks"]!.AsArray();
            Assert.Single(acks);
            Assert.Equal("cmd_1", acks[0]!["id"]!.GetValue<string>());
            Assert.Equal("done", acks[0]!["status"]!.GetValue<string>());
            Assert.Equal("ok", acks[0]!["detail"]!.GetValue<string>());
            Assert.Equal("sha256:abc", secondPayload["inventory_hash"]!.GetValue<string>());
            Assert.Null(secondPayload["inventory"]);

            await Task.Delay(200, TestContext.Current.CancellationToken);
            Assert.Equal(0, client.Count<CommandMessage>());
            Assert.Equal(0, client.Count<ConfigAvailableMessage>());
            Assert.Equal(0, client.Count<UpdateStatusMessage>());

            StatusMessage changed = TestDefaults.Status(44, "sha256:def");
            await SendProcessedAsync(engine, client, changed);
            engine.RequestHeartbeat();
            CapturedRequest third = await handler.WaitForRequestAsync(
                request => request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal), 3);
            JsonNode thirdPayload = third.Json();
            Assert.Equal(44, thirdPayload["config"]!["applied_version"]!.GetValue<int>());
            Assert.Null(thirdPayload["config"]!["pending_version"]);
            Assert.Equal("sha256:def", thirdPayload["inventory_hash"]!.GetValue<string>());
            Assert.Single(thirdPayload["inventory"]!.AsArray());
            Assert.Empty(thirdPayload["acks"]!.AsArray());
        }
        finally
        {
            if (client is not null) await client.DisposeAsync();
            await engine.StopAsync(CancellationToken.None);
        }
    }

    [Fact]
    public async Task EnrollFailureReturnsApiErrorAndStoresNothing()
    {
        using var temp = new TempRoot();
        string pipeName = TestDefaults.PipeName();
        var store = new FakeCredentialStore();
        var handler = new FakeApiHandler(request =>
        {
            if (request.PathAndQuery.StartsWith("/v1/booth/enroll", StringComparison.Ordinal))
                return ApiFixtures.Json("""{"error":"code expired or used","code":"expired"}""", HttpStatusCode.Gone);
            return ApiFixtures.Json(ApiFixtures.Heartbeat());
        });
        var engine = new SupervisorEngine(TestDefaults.Options(temp.Root, pipeName), store, handler);
        await engine.StartAsync(CancellationToken.None);
        PipeTestClient? client = null;
        try
        {
            client = await PipeTestClient.ConnectAsync(pipeName);
            await client.SendRawAsync("not json at all\n");
            await SendProcessedAsync(engine, client, new HelloMessage { Version = "1.4.27", Pid = Environment.ProcessId });
            await SendProcessedAsync(engine, client, new EnrollMessage { Code = "BADCODE1" });
            var result = await client.WaitForAsync<EnrollResultMessage>();
            Assert.False(result.Ok);
            Assert.Equal("code expired or used", result.Error);
            Assert.Null(result.BoothId);
            Assert.Null(result.Outlet);
            Assert.Equal(0, store.SaveCount);
            Assert.Null(store.Current);
            await Task.Delay(150, TestContext.Current.CancellationToken);
            Assert.Single(handler.Requests);
            Assert.StartsWith("/v1/booth/enroll", handler.Requests[0].PathAndQuery, StringComparison.Ordinal);
        }
        finally
        {
            if (client is not null) await client.DisposeAsync();
            await engine.StopAsync(CancellationToken.None);
        }
    }

    [Fact]
    public async Task WatchdogKillsHelloedClientWithoutStatusAndFreshHelloClearsIt()
    {
        using var temp = new TempRoot();
        string pipeName = TestDefaults.PipeName();
        var credential = new BoothCredential("bth_01", ApiFixtures.Token,
            new CredentialOutlet("out_1", "jajag", "Asia/Jakarta"), DateTimeOffset.UtcNow);
        var store = new FakeCredentialStore(credential);
        var handler = new FakeApiHandler(_ => ApiFixtures.Json(
            ApiFixtures.Heartbeat(configVersion: 43, releaseVersion: null, commandsJson: "[]")));
        var options = TestDefaults.Options(temp.Root, pipeName, statusTimeout: TimeSpan.FromMilliseconds(800));
        var engine = new SupervisorEngine(options, store, handler);
        await engine.StartAsync(CancellationToken.None);
        PipeTestClient? client = null;
        Process? first = null;
        Process? second = null;
        try
        {
            await handler.WaitForRequestAsync(
                request => request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal));
            client = await PipeTestClient.ConnectAsync(pipeName);
            first = StartChild();
            await SendProcessedAsync(engine, client, new HelloMessage { Version = "1.4.27", Pid = first.Id });
            using (var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5)))
                await first.WaitForExitAsync(timeout.Token);
            Assert.True(first.HasExited);
            CapturedRequest down = await handler.WaitForRequestAsync(
                request => request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal), 2);
            Assert.Equal("down", down.Json()["app"]!["state"]!.GetValue<string>());

            second = StartChild();
            await SendProcessedAsync(engine, client, new HelloMessage { Version = "1.4.27", Pid = second.Id });
            await SendProcessedAsync(engine, client, TestDefaults.Status(43));
            engine.RequestHeartbeat();
            CapturedRequest idle = await handler.WaitForRequestAsync(
                request => request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal), 3);
            Assert.Equal("idle", idle.Json()["app"]!["state"]!.GetValue<string>());
            Assert.False(second.HasExited);
        }
        finally
        {
            if (client is not null) await client.DisposeAsync();
            await engine.StopAsync(CancellationToken.None);
            foreach (Process? child in new[] { first, second })
            {
                if (child is null) continue;
                try
                {
                    if (!child.HasExited) child.Kill(entireProcessTree: true);
                }
                catch (Exception error) when (error is InvalidOperationException or System.ComponentModel.Win32Exception)
                {
                }
                child.Dispose();
            }
        }
    }

    [Fact]
    public async Task RejectsClientOutsideAllowedRoot()
    {
        if (!OperatingSystem.IsWindows()) return;
        using var temp = new TempRoot();
        string unrelated = Path.Combine(Path.GetTempPath(), "bykami-unrelated-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(unrelated);
        try
        {
            string pipeName = TestDefaults.PipeName();
            var store = new FakeCredentialStore();
            var handler = new FakeApiHandler(_ => ApiFixtures.Json(ApiFixtures.Heartbeat()));
            var options = TestDefaults.Options(temp.Root, pipeName, allowedClientRoot: unrelated);
            var engine = new SupervisorEngine(options, store, handler);
            await engine.StartAsync(CancellationToken.None);
            PipeTestClient? client = null;
            try
            {
                client = await PipeTestClient.ConnectAsync(pipeName);
                await client.WaitDisconnectedAsync(TimeSpan.FromSeconds(5));
                Assert.True(client.IsDisconnected);
            }
            finally
            {
                if (client is not null) await client.DisposeAsync();
                await engine.StopAsync(CancellationToken.None);
            }
        }
        finally
        {
            try { Directory.Delete(unrelated, true); } catch (IOException) { }
        }
    }

    [Fact]
    public async Task ServiceStopSendsExitWithRestartReason()
    {
        using var temp = new TempRoot();
        string pipeName = TestDefaults.PipeName();
        var store = new FakeCredentialStore();
        var handler = new FakeApiHandler(_ => ApiFixtures.Json(ApiFixtures.Heartbeat()));
        var engine = new SupervisorEngine(TestDefaults.Options(temp.Root, pipeName), store, handler);
        await engine.StartAsync(CancellationToken.None);
        PipeTestClient? client = null;
        Task? stop = null;
        try
        {
            client = await PipeTestClient.ConnectAsync(pipeName);
            await SendProcessedAsync(engine, client, new HelloMessage { Version = "1.4.27", Pid = Environment.ProcessId });
            stop = engine.StopAsync(CancellationToken.None);
            var exit = await client.WaitForAsync<ExitMessage>(TimeSpan.FromSeconds(5));
            Assert.Equal(ExitReason.Restart, exit.Reason);
            await client.DisposeAsync();
            client = null;
            await stop.WaitAsync(TimeSpan.FromSeconds(5), TestContext.Current.CancellationToken);
            stop = null;
        }
        finally
        {
            if (client is not null) await client.DisposeAsync();
            if (stop is not null)
            {
                await stop.WaitAsync(TimeSpan.FromSeconds(5), TestContext.Current.CancellationToken);
            }
            else
            {
                await engine.StopAsync(CancellationToken.None);
            }
        }
    }

    [Fact]
    public async Task ReconnectsAfterClientDisconnectAndUsesFreshHello()
    {
        using var temp = new TempRoot();
        string pipeName = TestDefaults.PipeName();
        var credential = new BoothCredential("bth_01", ApiFixtures.Token,
            new CredentialOutlet("out_1", "jajag", "Asia/Jakarta"), DateTimeOffset.UtcNow);
        var store = new FakeCredentialStore(credential);
        var handler = new FakeApiHandler(_ => ApiFixtures.Json(
            ApiFixtures.Heartbeat(configVersion: 43, releaseVersion: null, commandsJson: "[]")));
        var engine = new SupervisorEngine(TestDefaults.Options(temp.Root, pipeName), store, handler);
        await engine.StartAsync(CancellationToken.None);
        PipeTestClient? first = null;
        PipeTestClient? second = null;
        try
        {
            await handler.WaitForRequestAsync(
                request => request.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal));
            first = await PipeTestClient.ConnectAsync(pipeName);
            await SendProcessedAsync(engine, first, new HelloMessage { Version = "1.4.26", Pid = Environment.ProcessId });
            await SendProcessedAsync(engine, first, TestDefaults.Status(42));
            await first.DisposeAsync();
            first = null;
            DateTime detachDeadline = DateTime.UtcNow + TimeSpan.FromSeconds(5);
            while (engine.HasClient)
            {
                if (DateTime.UtcNow >= detachDeadline)
                    throw new TimeoutException("Supervisor did not detach the closed pipe client");
                await Task.Delay(5, TestContext.Current.CancellationToken);
            }

            second = await PipeTestClient.ConnectAsync(pipeName);
            await SendProcessedAsync(engine, second, new HelloMessage { Version = "1.4.27", Pid = Environment.ProcessId });
            await SendProcessedAsync(engine, second, TestDefaults.Status(43));
            engine.RequestHeartbeat();
            CapturedRequest request = await handler.WaitForRequestAsync(
                item => item.PathAndQuery.StartsWith("/v1/booth/heartbeat", StringComparison.Ordinal), 2);
            JsonNode payload = request.Json();
            Assert.Equal("1.4.27", payload["versions"]!["app"]!.GetValue<string>());
            Assert.Equal("idle", payload["app"]!["state"]!.GetValue<string>());
            Assert.Equal(43, payload["config"]!["applied_version"]!.GetValue<int>());
        }
        finally
        {
            if (first is not null) await first.DisposeAsync();
            if (second is not null) await second.DisposeAsync();
            await engine.StopAsync(CancellationToken.None);
        }
    }

    private static Process StartChild()
    {
        var info = OperatingSystem.IsWindows()
            ? new ProcessStartInfo(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.System), "ping.exe"),
                "-n 60 127.0.0.1")
            : new ProcessStartInfo("/bin/sleep", "60");
        info.UseShellExecute = false;
        info.CreateNoWindow = true;
        if (OperatingSystem.IsWindows())
        {
            info.RedirectStandardOutput = true;
        }
        return Process.Start(info) ?? throw new InvalidOperationException("Could not start ping");
    }
}
