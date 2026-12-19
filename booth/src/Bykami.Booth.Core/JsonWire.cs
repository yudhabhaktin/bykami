using System.Globalization;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace Bykami.Booth.Core;

// Wire timestamps are RFC 3339 UTC, matching Go's time.Time encoding and the plan fixtures.
internal sealed class Rfc3339DateTimeOffsetConverter : JsonConverter<DateTimeOffset>
{
    public override DateTimeOffset Read(ref Utf8JsonReader reader, Type typeToConvert, JsonSerializerOptions options)
    {
        if (reader.TokenType != JsonTokenType.String) throw new JsonException("Expected an RFC 3339 timestamp");
        try
        {
            return reader.GetDateTimeOffset();
        }
        catch (Exception error) when (error is FormatException or InvalidOperationException)
        {
            throw new JsonException("Invalid RFC 3339 timestamp", error);
        }
    }

    public override void Write(Utf8JsonWriter writer, DateTimeOffset value, JsonSerializerOptions options)
        => writer.WriteStringValue(value.ToUniversalTime().UtcDateTime.ToString("yyyy-MM-dd'T'HH:mm:ss.FFFFFFF'Z'", CultureInfo.InvariantCulture));
}
