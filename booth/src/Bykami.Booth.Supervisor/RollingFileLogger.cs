using System.Globalization;
using System.Text;
using Microsoft.Extensions.Logging;

namespace Bykami.Booth.Supervisor;

public sealed class RollingFileLoggerProvider : ILoggerProvider
{
    private readonly string directory;
    private readonly string currentPath;
    private readonly int retainDays;
    private readonly TimeProvider time;
    private readonly object gate = new();
    private DateOnly lastCheckedDate;

    public RollingFileLoggerProvider(string directory, int retainDays = 14, TimeProvider? time = null)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(directory);
        if (retainDays <= 0) throw new ArgumentOutOfRangeException(nameof(retainDays));
        this.directory = Path.GetFullPath(directory);
        this.retainDays = retainDays;
        this.time = time ?? TimeProvider.System;
        currentPath = Path.Combine(this.directory, "supervisor.log");
        Directory.CreateDirectory(this.directory);
        lock (gate)
        {
            PruneLocked();
        }
    }

    public string CurrentPath => currentPath;

    public ILogger CreateLogger(string categoryName) => new RollingFileLogger(this, categoryName);

    public void Dispose()
    {
    }

    private void Write(string category, LogLevel level, string message, Exception? exception, DateTimeOffset now)
    {
        var line = new StringBuilder();
        line.Append(now.ToUniversalTime().ToString("yyyy-MM-dd'T'HH:mm:ss.fff'Z'", CultureInfo.InvariantCulture));
        line.Append(" [").Append(level).Append("] ").Append(category).Append(": ");
        line.Append(message.Replace('\r', ' ').Replace('\n', ' '));
        if (exception is not null)
        {
            line.Append(" | ").Append(exception.GetType().Name).Append(": ");
            line.Append(exception.Message.Replace('\r', ' ').Replace('\n', ' '));
        }
        line.Append('\n');
        lock (gate)
        {
            DateOnly today = DateOnly.FromDateTime(now.UtcDateTime);
            if (today != lastCheckedDate)
            {
                RotateLocked(today);
                PruneLocked();
                lastCheckedDate = today;
            }
            using var stream = new FileStream(currentPath, FileMode.Append, FileAccess.Write, FileShare.ReadWrite);
            byte[] bytes = Encoding.UTF8.GetBytes(line.ToString());
            stream.Write(bytes);
        }
    }

    private void RotateLocked(DateOnly today)
    {
        if (!File.Exists(currentPath)) return;
        DateTime lastWrite = File.GetLastWriteTimeUtc(currentPath);
        DateOnly written = DateOnly.FromDateTime(lastWrite);
        if (written >= today) return;
        string archive = Path.Combine(directory, $"supervisor-{written:yyyyMMdd}.log");
        try
        {
            using (var source = new FileStream(currentPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite))
            using (var target = new FileStream(archive, FileMode.Append, FileAccess.Write, FileShare.Read))
                source.CopyTo(target);
            File.Delete(currentPath);
        }
        catch (IOException)
        {
        }
    }

    private void PruneLocked()
    {
        DateTime cutoff = time.GetUtcNow().UtcDateTime.AddDays(-retainDays);
        try
        {
            foreach (string file in Directory.EnumerateFiles(directory, "supervisor-*.log"))
            {
                if (File.GetLastWriteTimeUtc(file) < cutoff)
                {
                    try { File.Delete(file); } catch (IOException) { }
                }
            }
        }
        catch (IOException)
        {
        }
    }

    private sealed class RollingFileLogger(RollingFileLoggerProvider provider, string category) : ILogger
    {
        public IDisposable? BeginScope<TState>(TState state) where TState : notnull => null;

        public bool IsEnabled(LogLevel logLevel) => logLevel != LogLevel.None;

        public void Log<TState>(LogLevel logLevel, EventId eventId, TState state, Exception? exception,
            Func<TState, Exception?, string> formatter)
        {
            if (!IsEnabled(logLevel)) return;
            provider.Write(category, logLevel, formatter(state, exception), exception, provider.time.GetUtcNow());
        }
    }
}
