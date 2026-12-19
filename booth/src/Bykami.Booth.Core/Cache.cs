namespace Bykami.Booth.Core;

/// <summary>
/// Clears only the synced-frames cache directory under the data root. Built-in
/// templates live in the binary; originals, sheets, clips and snapshots are
/// never touched.
/// </summary>
public static class SyncedFramesCache
{
    public const string DirectoryName = "frames";

    public static int Clear(string dataRoot)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(dataRoot);
        string directory = Path.Combine(Path.GetFullPath(dataRoot), DirectoryName);
        if (!Directory.Exists(directory)) return 0;
        if (File.GetAttributes(directory).HasFlag(FileAttributes.ReparsePoint)) return 0;
        int deleted = 0;
        foreach (string entry in Directory.GetFileSystemEntries(directory))
        {
            if (File.GetAttributes(entry).HasFlag(FileAttributes.ReparsePoint))
            {
                if (Directory.Exists(entry)) Directory.Delete(entry, recursive: false);
                else
                {
                    File.Delete(entry);
                    deleted++;
                }
                continue;
            }
            if (Directory.Exists(entry))
            {
                deleted += Directory.GetFiles(entry, "*", SearchOption.AllDirectories).Length;
                Directory.Delete(entry, recursive: true);
            }
            else
            {
                File.Delete(entry);
                deleted++;
            }
        }
        return deleted;
    }
}
