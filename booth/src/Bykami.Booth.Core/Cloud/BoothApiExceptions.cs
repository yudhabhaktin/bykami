using System.Net;

namespace Bykami.Booth.Core.Cloud;

public class BoothApiException : Exception
{
    public BoothApiException(HttpStatusCode statusCode, string error, string? code = null, Exception? inner = null)
        : base($"Booth API error {(int)statusCode}: {error}", inner)
    {
        StatusCode = statusCode;
        Error = error;
        Code = code;
    }

    public HttpStatusCode StatusCode { get; }
    public string Error { get; }
    public string? Code { get; }
}

public sealed class BoothUpgradeRequiredException : BoothApiException
{
    public BoothUpgradeRequiredException(string error, string? code = "upgrade_required", Exception? inner = null)
        : base(HttpStatusCode.UpgradeRequired, error, code ?? "upgrade_required", inner)
    {
    }
}

public sealed class BoothApiTransportException : Exception
{
    public BoothApiTransportException(string message, bool timedOut, Exception? inner = null) : base(message, inner)
    {
        TimedOut = timedOut;
    }

    public bool TimedOut { get; }
}

public sealed class BoothApiProtocolException : Exception
{
    public BoothApiProtocolException(string message, Exception? inner = null) : base(message, inner)
    {
    }
}
