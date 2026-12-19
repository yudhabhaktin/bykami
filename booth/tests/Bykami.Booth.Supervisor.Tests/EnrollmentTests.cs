using System.Net;
using Xunit;

namespace Bykami.Booth.Supervisor.Tests;

public class EnrollmentTests
{
    [Fact]
    public async Task SpentCodeKeepsPriorCredentialAndOutputIsRedacted()
    {
        using var handler = new FakeApiHandler(_ => ApiFixtures.Json(ApiFixtures.EnrollSuccess));
        var store = new FakeCredentialStore();
        using var output = new StringWriter();
        using var error = new StringWriter();
        string[] args = ["--enroll", "TEST2345", "--root", Path.GetRandomFileName()];
        Assert.Equal(0, await Program.EnrollAsync(args, handler, output, error, store));
        Assert.Equal("enrolled bth_01 jajag", output.ToString().Trim());
        var request = Assert.Single(handler.Requests);
        Assert.Equal("supervisor", request.Header("Bykami-Booth-Component"));
        Assert.StartsWith("enroll-", request.Header("Idempotency-Key"));
        Assert.DoesNotContain(args[1], request.Header("Idempotency-Key"));
        handler.Responder = _ => ApiFixtures.Json("""{"error":"TEST2345 tok_enrolled"}""", HttpStatusCode.Gone);
        Assert.Equal(1, await Program.EnrollAsync(args, handler, output, error, store));
        Assert.Contains("410", error.ToString());
        Assert.DoesNotContain(args[1], error.ToString());
        Assert.DoesNotContain(ApiFixtures.Token, error.ToString());
        Assert.Equal(ApiFixtures.Token, Assert.Single(store.Saved).Token);
    }
}
