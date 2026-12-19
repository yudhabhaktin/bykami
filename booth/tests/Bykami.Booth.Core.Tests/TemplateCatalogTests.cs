using System.Text.Json;

public class TemplateCatalogTests
{
    private static string WriteTemplate(string directory, string id, string name, string? overlay = "frame.png",
        object? cells = null, byte[]? art = null, string? rawJson = null)
    {
        string folder = Path.Combine(directory, id);
        Directory.CreateDirectory(folder);
        if (rawJson is not null)
        {
            File.WriteAllText(Path.Combine(folder, "template.json"), rawJson);
            return folder;
        }
        var manifest = new Dictionary<string, object>
        {
            ["name"] = name,
            ["layout"] = "4r",
            ["cells"] = cells ?? new[] { new { x = 1, y = 2, w = 100, h = 200 } }
        };
        if (overlay is not null) manifest["overlay"] = overlay;
        File.WriteAllText(Path.Combine(folder, "template.json"), JsonSerializer.Serialize(manifest));
        if (overlay is not null && art is not null)
            File.WriteAllBytes(Path.Combine(folder, overlay), art);
        return folder;
    }

    [Fact]
    public void MergePrecedenceIsBuiltinThenSyncedThenLocalAndInvalidFoldersAreSkipped()
    {
        string root = Directory.CreateTempSubdirectory().FullName;
        try
        {
            string builtinDir = Path.Combine(root, "builtin");
            string syncedDir = Path.Combine(root, "synced");
            string localDir = Path.Combine(root, "local");
            WriteTemplate(builtinDir, "a", "Builtin A");
            WriteTemplate(builtinDir, "b", "Builtin B");
            WriteTemplate(builtinDir, "only-builtin", "Builtin Only");

            WriteTemplate(syncedDir, "a", "Synced A");
            WriteTemplate(syncedDir, "c", "Synced C");
            WriteTemplate(syncedDir, "broken", "", rawJson: "{\"name\":");
            WriteTemplate(syncedDir, "outside", "Outside",
                cells: new[] { new { x = 1199, y = 0, w = 100, h = 10 } });

            WriteTemplate(localDir, "b", "Local B");
            WriteTemplate(localDir, "a", "Local A");
            WriteTemplate(localDir, "d", "Local D");
            string missingManifest = Path.Combine(localDir, "missing");
            Directory.CreateDirectory(missingManifest);
            File.WriteAllBytes(Path.Combine(missingManifest, "frame.png"), [1, 2, 3]);

            var log = new List<string>();
            var builtin = TemplateCatalog.LoadDirectory(builtinDir, log.Add);
            var merged = TemplateCatalog.Load(builtin, syncedDir, localDir, log.Add);

            Assert.Equal(new[] { "a", "b", "only-builtin", "c", "d" }, merged.Select(entry => entry.Id));
            Assert.Equal("Local A", merged.Single(entry => entry.Id == "a").Name);
            Assert.Equal("Local B", merged.Single(entry => entry.Id == "b").Name);
            Assert.Equal("Builtin Only", merged.Single(entry => entry.Id == "only-builtin").Name);
            Assert.Equal("Synced C", merged.Single(entry => entry.Id == "c").Name);
            Assert.Equal("Local D", merged.Single(entry => entry.Id == "d").Name);
            Assert.Contains(log, line => line.Contains("broken"));
            Assert.Contains(log, line => line.Contains("outside"));
            Assert.Contains(log, line => line.Contains("missing"));
            Assert.Empty(TemplateCatalog.LoadDirectory(Path.Combine(root, "absent"), log.Add));
            Assert.True(log.Count >= 3);
        }
        finally
        {
            Directory.Delete(root, true);
        }
    }

    [Fact]
    public void EntryAssetValidationRejectsTraversalAndMissingFiles()
    {
        string root = Directory.CreateTempSubdirectory().FullName;
        try
        {
            WriteTemplate(root, "ok", "OK", overlay: "../escape.png");
            var entry = TemplateCatalog.LoadEntry("ok", name => File.OpenRead(Path.Combine(root, "ok", name)));
            Assert.Throws<InvalidDataException>(() => entry.OpenAsset("overlay"));
            Assert.Throws<FileNotFoundException>(() => entry.OpenAsset("background"));
            Assert.Throws<FileNotFoundException>(() => entry.OpenAsset("unknown"));
        }
        finally
        {
            Directory.Delete(root, true);
        }
    }
}
