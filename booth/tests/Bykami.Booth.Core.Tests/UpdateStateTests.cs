using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Xunit;

public sealed class UpdateStateTests
{
    private static string TempDir()
    {
        string path = Path.Combine(Path.GetTempPath(), "bykami-update-state-tests", Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(path);
        return path;
    }

    private static void Cleanup(string path)
    {
        try
        {
            if (Directory.Exists(path)) Directory.Delete(path, recursive: true);
        }
        catch (IOException)
        {
        }
        catch (UnauthorizedAccessException)
        {
        }
    }

    [Fact]
    public void RoundTripsAllPlanFieldsAtomically()
    {
        string root = TempDir();
        try
        {
            string path = UpdateStateStore.UpdateStatePath(root);
            DateTimeOffset since = new(2026, 12, 19, 4, 5, 6, TimeSpan.Zero);
            var state = new UpdateState
            {
                Current = "1.4.27",
                Previous = "1.4.26",
                Pending = "1.4.28",
                Attempts = 2,
                Bad = ["1.4.25", "1.4.24"],
                Floor = "1.4.20",
                Stage = UpdateStages.Swapping,
                Since = since,
                LastError = "waiting"
            };
            UpdateStateStore.Save(path, state);
            Assert.Equal(Path.Combine(root, "state", "update.json"), path);
            Assert.Empty(Directory.GetFiles(Path.GetDirectoryName(path)!, "*.tmp-*"));
            using (JsonDocument document = JsonDocument.Parse(File.ReadAllText(path)))
            {
                JsonElement json = document.RootElement;
                Assert.Equal("1.4.27", json.GetProperty("current").GetString());
                Assert.Equal("1.4.26", json.GetProperty("previous").GetString());
                Assert.Equal("1.4.28", json.GetProperty("pending").GetString());
                Assert.Equal(2, json.GetProperty("attempts").GetInt32());
                Assert.Equal(new[] { "1.4.25", "1.4.24" },
                    json.GetProperty("bad").EnumerateArray().Select(item => item.GetString()).ToArray());
                Assert.Equal("1.4.20", json.GetProperty("floor").GetString());
                Assert.Equal("swapping", json.GetProperty("stage").GetString());
                Assert.Equal("2026-12-19T04:05:06Z", json.GetProperty("since").GetString());
                Assert.Equal("waiting", json.GetProperty("last_error").GetString());
            }
            UpdateState loaded = UpdateStateStore.Load(path)!;
            Assert.Equal(state.Current, loaded.Current);
            Assert.Equal(state.Previous, loaded.Previous);
            Assert.Equal(state.Pending, loaded.Pending);
            Assert.Equal(state.Attempts, loaded.Attempts);
            Assert.Equal(state.Bad, loaded.Bad);
            Assert.Equal(state.Floor, loaded.Floor);
            Assert.Equal(state.Stage, loaded.Stage);
            Assert.Equal(state.Since, loaded.Since);
            Assert.Equal(state.LastError, loaded.LastError);

            UpdateState idle = state with
            {
                Pending = null,
                Attempts = 0,
                Stage = UpdateStages.Idle,
                Since = since.AddMinutes(5),
                LastError = null
            };
            UpdateStateStore.Save(path, idle);
            Assert.Empty(Directory.GetFiles(Path.GetDirectoryName(path)!, "*.tmp-*"));
            UpdateState reloaded = UpdateStateStore.Load(path)!;
            Assert.Equal(idle.Current, reloaded.Current);
            Assert.Equal(idle.Pending, reloaded.Pending);
            Assert.Equal(idle.Attempts, reloaded.Attempts);
            Assert.Equal(idle.Stage, reloaded.Stage);
            Assert.Equal(idle.Since, reloaded.Since);
            Assert.Equal(idle.LastError, reloaded.LastError);
            Assert.Null(UpdateStateStore.Load(Path.Combine(root, "state", "missing.json")));
        }
        finally
        {
            Cleanup(root);
        }
    }

    [Fact]
    public void ParsesMinimalStateAndRejectsInvalidDocuments()
    {
        UpdateState minimal = UpdateStateStore.Parse("""{"current":"1.2.3","stage":"idle"}""");
        Assert.Equal("1.2.3", minimal.Current);
        Assert.Null(minimal.Previous);
        Assert.Null(minimal.Pending);
        Assert.Equal(0, minimal.Attempts);
        Assert.Empty(minimal.Bad);
        Assert.Null(minimal.Floor);
        Assert.Equal(UpdateStages.Idle, minimal.Stage);
        Assert.Null(minimal.Since);
        Assert.Null(minimal.LastError);

        string[] invalid =
        [
            "",
            "not json",
            "[]",
            "{}",
            """{"current":"1.2","stage":"idle"}""",
            """{"current":"1.2.3"}""",
            """{"current":"1.2.3","stage":"bogus"}""",
            """{"current":"1.2.3","stage":"idle","previous":"1.2"}""",
            """{"current":"1.2.3","stage":"idle","pending":12}""",
            """{"current":"1.2.3","stage":"idle","floor":"01.2.3"}""",
            """{"current":"1.2.3","stage":"idle","attempts":-1}""",
            """{"current":"1.2.3","stage":"idle","attempts":"one"}""",
            """{"current":"1.2.3","stage":"idle","bad":"1.2.4"}""",
            """{"current":"1.2.3","stage":"idle","bad":["1.2"]}""",
            """{"current":"1.2.3","stage":"idle","since":"yesterday"}""",
            """{"current":"1.2.3","stage":"idle","since":123}""",
            """{"current":"1.2.3","stage":"idle","last_error":5}""",
            """{"current":"1.2.3","current":"1.2.3","stage":"idle"}""",
            """{"current":"1.2.3","stage":"idle",}"""
        ];
        foreach (string json in invalid)
            Assert.Throws<InvalidDataException>(() => UpdateStateStore.Parse(json));
    }

    [Fact]
    public void SaveValidatesBeforeReplacingTheExistingFile()
    {
        string root = TempDir();
        try
        {
            string path = UpdateStateStore.UpdateStatePath(root);
            var valid = new UpdateState { Current = "1.2.3", Stage = UpdateStages.Idle };
            UpdateStateStore.Save(path, valid);
            var invalid = new UpdateState { Current = "1.2.3", Attempts = -4, Stage = UpdateStages.Idle };
            Assert.Throws<InvalidDataException>(() => UpdateStateStore.Save(path, invalid));
            Assert.Equal(valid.Current, UpdateStateStore.Load(path)!.Current);
            Assert.Equal(valid.Stage, UpdateStateStore.Load(path)!.Stage);
            Assert.Empty(Directory.GetFiles(Path.GetDirectoryName(path)!, "*.tmp-*"));
            Assert.Throws<InvalidDataException>(() =>
                UpdateStateStore.Parse("""{"current":"1.2.3","stage":"idle"}""".Replace("1.2.3", "1.2")));
        }
        finally
        {
            Cleanup(root);
        }
    }

    [Fact]
    public void CurrentVersionPointerRoundTripsWithLauncherConventions()
    {
        string root = TempDir();
        try
        {
            string path = UpdateStateStore.CurrentVersionPath(root);
            Assert.Equal(Path.Combine(root, "state", "current-version"), path);
            Assert.Null(UpdateStateStore.ReadCurrentVersion(root));
            UpdateStateStore.WriteCurrentVersion(root, "1.4.28");
            Assert.Equal("1.4.28", File.ReadAllText(path));
            Assert.Equal("1.4.28", UpdateStateStore.ReadCurrentVersion(root));
            Assert.Empty(Directory.GetFiles(Path.GetDirectoryName(path)!, "*.tmp-*"));

            File.WriteAllText(path, " 1.4.29 \r\n");
            Assert.Equal("1.4.29", UpdateStateStore.ReadCurrentVersion(root));
            File.WriteAllText(path, "1.5.1", new UTF8Encoding(true));
            Assert.Equal("1.5.1", UpdateStateStore.ReadCurrentVersion(root));

            File.WriteAllText(path, "1.4");
            Assert.Throws<InvalidDataException>(() => UpdateStateStore.ReadCurrentVersion(root));
            Assert.Throws<ArgumentException>(() => UpdateStateStore.WriteCurrentVersion(root, "1.4"));
            Assert.Throws<ArgumentException>(() => UpdateStateStore.WriteCurrentVersion(root, "../1.2.3"));
        }
        finally
        {
            Cleanup(root);
        }
    }

    [Fact]
    public void ManifestUrgentIsOptionalAndStrict()
    {
        using var key = ECDsa.Create(ECCurve.NamedCurves.nistP256);
        byte[] zip = [1, 2, 3];
        string hash = Convert.ToHexStringLower(SHA256.HashData(zip));
        Manifest manifest = new("release", "bykami-booth", "1.4.28", "abc", DateTimeOffset.UtcNow, "1.4.20", 1,
            new Requirements(22621), [new ReleaseFile("bykami-booth-1.4.28-win-x64.zip", 3, hash)],
            ["1001_spool_job.sql"], hash);
        Assert.False(manifest.Urgent);
        var options = new JsonSerializerOptions { PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower };
        byte[] withoutUrgent = JsonSerializer.SerializeToUtf8Bytes(manifest, options);
        Assert.DoesNotContain("urgent", Encoding.UTF8.GetString(withoutUrgent), StringComparison.Ordinal);
        string Sign(byte[] data) => Convert.ToBase64String(key.SignData(
            (byte[])[.. "bykami-booth-manifest-v1\n"u8, .. data], HashAlgorithmName.SHA256,
            DSASignatureFormat.IeeeP1363FixedFieldConcatenation));
        Assert.False(Updates.Verify(withoutUrgent, Sign(withoutUrgent), key, "1.4.28").Urgent);

        byte[] withUrgent = JsonSerializer.SerializeToUtf8Bytes(manifest with { Urgent = true }, options);
        Assert.Contains("\"urgent\":true", Encoding.UTF8.GetString(withUrgent), StringComparison.Ordinal);
        Assert.True(Updates.Verify(withUrgent, Sign(withUrgent), key, "1.4.28").Urgent);

        byte[] explicitFalse = Encoding.UTF8.GetBytes(
            Encoding.UTF8.GetString(withoutUrgent).Insert(
                Encoding.UTF8.GetString(withoutUrgent).LastIndexOf('}'), ",\"urgent\":false"));
        Assert.False(Updates.Verify(explicitFalse, Sign(explicitFalse), key, "1.4.28").Urgent);

        byte[] wrongType = Encoding.UTF8.GetBytes(
            Encoding.UTF8.GetString(withoutUrgent).Insert(
                Encoding.UTF8.GetString(withoutUrgent).LastIndexOf('}'), ",\"urgent\":\"yes\""));
        Assert.ThrowsAny<Exception>(() => Updates.Verify(wrongType, Sign(wrongType), key, "1.4.28"));
    }

    [Fact]
    public void PlanHonorsConfiguredUpdateWindowWithoutChangingTheDefault()
    {
        var idle = new Activity(false, true, false, false, TimeSpan.FromSeconds(30));
        Assert.Equal(UpdateAction.Defer,
            Updates.Plan("1.0.9", "1.0.10", "1.0.5", "1.0.0", new TimeOnly(12, 0), idle));
        Assert.Equal(UpdateAction.Install,
            Updates.Plan("1.0.9", "1.0.10", "1.0.5", "1.0.0", new TimeOnly(12, 0), idle,
                window: new UpdateWindow(new TimeOnly(11, 30), new TimeOnly(13, 0))));
        Assert.Equal(UpdateAction.Defer,
            Updates.Plan("1.0.9", "1.0.10", "1.0.5", "1.0.0", new TimeOnly(23, 0), idle,
                window: new UpdateWindow(new TimeOnly(11, 30), new TimeOnly(13, 0))));
        Assert.Equal(UpdateAction.Defer,
            Updates.Plan("1.0.9", "1.0.10", "1.0.5", "1.0.0", new TimeOnly(23, 0), idle,
                window: new UpdateWindow(new TimeOnly(22, 30), new TimeOnly(22, 30))));
        Assert.Equal(UpdateAction.Install,
            Updates.Plan("1.0.9", "1.0.10", "1.0.5", "1.0.0", new TimeOnly(12, 0), idle, urgent: true,
                window: new UpdateWindow(new TimeOnly(11, 30), new TimeOnly(13, 0))));
    }

    [Fact]
    public void VersionHelpersUseStrictCanonicalSemver()
    {
        Assert.True(Updates.IsCanonicalVersion("1.2.3"));
        Assert.False(Updates.IsCanonicalVersion("1.2"));
        Assert.False(Updates.IsCanonicalVersion("1.02.3"));
        Assert.False(Updates.IsCanonicalVersion("1.2.3.0"));
        Assert.False(Updates.IsCanonicalVersion(null));
        Assert.True(Updates.IsBelow("1.2.3", "1.2.4"));
        Assert.False(Updates.IsBelow("1.2.4", "1.2.4"));
        Assert.Equal("1.3.0", Updates.MaxVersion("1.2.9", "1.3.0"));
        Assert.Equal("1.10.0", Updates.MaxVersion("1.10.0", "1.9.9"));
    }
}
