using System.Security.AccessControl;
using System.Security.Principal;
using System.Text;
using Bykami.Booth.Supervisor;
using Xunit;

namespace Bykami.Booth.Supervisor.Tests;

public sealed class CredentialStoreTests
{
    [Fact]
    public void DpapiStoreRoundTripsEncryptsAndAppliesAcl()
    {
        if (!OperatingSystem.IsWindows()) return;
        using var temp = new TempRoot();
        var store = new DpapiCredentialStore(temp.Root);
        string secrets = Path.Combine(temp.Root, "secrets");
        Assert.True(Directory.Exists(secrets));
        Assert.Null(store.Load());

        var credential = new BoothCredential(
            "bth_01",
            "tok_secret_value",
            new CredentialOutlet("out_1", "jajag", "Asia/Jakarta"),
            new DateTimeOffset(2027, 1, 10, 8, 0, 0, TimeSpan.Zero));
        store.Save(credential);
        string path = store.CredentialPath;
        Assert.Equal(Path.Combine(secrets, "credential.bin"), path);
        Assert.True(File.Exists(path));
        string raw = Encoding.UTF8.GetString(File.ReadAllBytes(path));
        Assert.DoesNotContain("tok_secret_value", raw);
        Assert.DoesNotContain("bth_01", raw);

        var loaded = store.Load();
        Assert.NotNull(loaded);
        Assert.Equal(credential.BoothId, loaded!.BoothId);
        Assert.Equal(credential.Token, loaded.Token);
        Assert.Equal(credential.Outlet, loaded.Outlet);
        Assert.Equal(credential.EnrolledAt, loaded.EnrolledAt);

        var second = credential with { Token = "tok_second" };
        store.Save(second);
        Assert.Equal("tok_second", store.Load()!.Token);
        Assert.False(File.Exists(path + ".tmp"));

        var directoryRules = new DirectoryInfo(secrets).GetAccessControl()
            .GetAccessRules(includeExplicit: true, includeInherited: true, targetType: typeof(SecurityIdentifier))
            .Cast<FileSystemAccessRule>()
            .ToList();
        var fileRules = new FileInfo(path).GetAccessControl()
            .GetAccessRules(includeExplicit: true, includeInherited: true, targetType: typeof(SecurityIdentifier))
            .Cast<FileSystemAccessRule>()
            .ToList();
        foreach (var rules in new[] { directoryRules, fileRules })
        {
            AssertAllow(rules, WellKnownSidType.LocalSystemSid, FileSystemRights.FullControl);
            AssertAllow(rules, WellKnownSidType.BuiltinAdministratorsSid, FileSystemRights.FullControl);
            var users = AssertAllow(rules, WellKnownSidType.BuiltinUsersSid, FileSystemRights.Read);
            Assert.True((users & FileSystemRights.Read) == FileSystemRights.Read);
            Assert.False((users & FileSystemRights.WriteData) == FileSystemRights.WriteData);
        }
    }

    private static FileSystemRights AssertAllow(IEnumerable<FileSystemAccessRule> rules,
        WellKnownSidType sidType, FileSystemRights required)
    {
        var sid = new SecurityIdentifier(sidType, null);
        var rule = rules.Single(rule => rule.IdentityReference.Equals(sid) &&
            rule.AccessControlType == AccessControlType.Allow);
        Assert.True((rule.FileSystemRights & required) == required,
            $"Expected {required} for {sidType}, got {rule.FileSystemRights}");
        return rule.FileSystemRights;
    }
}
