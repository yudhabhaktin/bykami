using System.Globalization;
using System.IO;
using System.Text;

namespace Bykami.Booth.App;

/// <summary>Small append-only app log under &lt;root&gt;/logs/app.log. Never pass secrets.</summary>
internal static class AppLog
{
    private static readonly object Gate = new();

    public static void Write(string root, string message)
    {
        try
        {
            string directory = Path.Combine(root, "logs");
            Directory.CreateDirectory(directory);
            string line = DateTimeOffset.UtcNow.ToString("yyyy-MM-dd'T'HH:mm:ss.fff'Z'", CultureInfo.InvariantCulture) +
                " " + message.Replace('\r', ' ').Replace('\n', ' ') + "\n";
            lock (Gate)
            {
                File.AppendAllText(Path.Combine(directory, "app.log"), line, Encoding.UTF8);
            }
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or ArgumentException)
        {
        }
    }
}
