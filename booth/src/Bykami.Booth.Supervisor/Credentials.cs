using System.Globalization;
using System.Security.AccessControl;
using System.Security.Cryptography;
using System.Security.Principal;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace Bykami.Booth.Supervisor;

public sealed record CredentialOutlet(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("code")] string Code,
    [property: JsonPropertyName("timezone")] string Timezone);

public sealed record BoothCredential(
    [property: JsonPropertyName("booth_id")] string BoothId,
    [property: JsonPropertyName("token")] string Token,
    [property: JsonPropertyName("outlet")] CredentialOutlet Outlet,
    [property: JsonPropertyName("enrolled_at")] DateTimeOffset EnrolledAt);

public interface ICredentialStore
{
    BoothCredential? Load();
    void Save(BoothCredential credential);
}

public sealed class DpapiCredentialStore : ICredentialStore
{
    private const string CredentialFileName = "credential.bin";
    private readonly string directory;
    private readonly string path;

    public DpapiCredentialStore(string root)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(root);
        directory = Path.Combine(Path.GetFullPath(root), "secrets");
        path = Path.Combine(directory, CredentialFileName);
        Directory.CreateDirectory(directory);
        WindowsFileAcl.ApplyDirectory(directory);
    }

    public string CredentialPath => path;

    public BoothCredential? Load()
    {
        if (!File.Exists(path)) return null;
        byte[] encrypted = File.ReadAllBytes(path);
        byte[] plain = ProtectedData.Unprotect(encrypted, null, DataProtectionScope.LocalMachine);
        try
        {
            var document = JsonSerializer.Deserialize<CredentialDocument>(plain)
                ?? throw new InvalidDataException("Credential file is empty.");
            if (string.IsNullOrWhiteSpace(document.BoothId) || string.IsNullOrWhiteSpace(document.Token) ||
                document.Outlet is null || string.IsNullOrWhiteSpace(document.Outlet.Id) ||
                string.IsNullOrWhiteSpace(document.Outlet.Code) || string.IsNullOrWhiteSpace(document.Outlet.Timezone))
                throw new InvalidDataException("Credential file is missing required fields.");
            DateTimeOffset enrolledAt = DateTimeOffset.Parse(document.EnrolledAt, CultureInfo.InvariantCulture,
                DateTimeStyles.RoundtripKind);
            return new BoothCredential(document.BoothId, document.Token, document.Outlet, enrolledAt);
        }
        finally
        {
            CryptographicOperations.ZeroMemory(plain);
        }
    }

    public void Save(BoothCredential credential)
    {
        ArgumentNullException.ThrowIfNull(credential);
        if (string.IsNullOrWhiteSpace(credential.BoothId) || string.IsNullOrWhiteSpace(credential.Token) ||
            credential.Outlet is null || string.IsNullOrWhiteSpace(credential.Outlet.Id) ||
            string.IsNullOrWhiteSpace(credential.Outlet.Code) || string.IsNullOrWhiteSpace(credential.Outlet.Timezone))
            throw new ArgumentException("Credential is missing required fields.", nameof(credential));

        var document = new CredentialDocument(
            credential.BoothId,
            credential.Token,
            credential.Outlet,
            SupervisorOptions.FormatTimestamp(credential.EnrolledAt));
        byte[] plain = JsonSerializer.SerializeToUtf8Bytes(document);
        byte[] encrypted;
        try
        {
            encrypted = ProtectedData.Protect(plain, null, DataProtectionScope.LocalMachine);
        }
        finally
        {
            CryptographicOperations.ZeroMemory(plain);
        }

        Directory.CreateDirectory(directory);
        WindowsFileAcl.ApplyDirectory(directory);
        string temporary = path + ".tmp";
        try
        {
            File.WriteAllBytes(temporary, encrypted);
            File.Move(temporary, path, true);
            WindowsFileAcl.ApplyFile(path);
        }
        finally
        {
            CryptographicOperations.ZeroMemory(encrypted);
            if (File.Exists(temporary))
            {
                try { File.Delete(temporary); } catch (IOException) { }
            }
        }
    }

    private sealed record CredentialDocument(
        [property: JsonPropertyName("booth_id")] string BoothId,
        [property: JsonPropertyName("token")] string Token,
        [property: JsonPropertyName("outlet")] CredentialOutlet Outlet,
        [property: JsonPropertyName("enrolled_at")] string EnrolledAt);
}

internal static class WindowsFileAcl
{
    public static void ApplyDirectory(string path)
    {
        if (!OperatingSystem.IsWindows()) return;
        var security = new DirectorySecurity();
        security.SetAccessRuleProtection(isProtected: true, preserveInheritance: false);
        AddRules(security, InheritanceFlags.ContainerInherit | InheritanceFlags.ObjectInherit);
        new DirectoryInfo(path).SetAccessControl(security);
    }

    public static void ApplyFile(string path)
    {
        if (!OperatingSystem.IsWindows()) return;
        var security = new FileSecurity();
        security.SetAccessRuleProtection(isProtected: true, preserveInheritance: false);
        AddRules(security, InheritanceFlags.None);
        new FileInfo(path).SetAccessControl(security);
    }

    private static void AddRules(FileSystemSecurity security, InheritanceFlags inheritance)
    {
        var system = new SecurityIdentifier(WellKnownSidType.LocalSystemSid, null);
        var administrators = new SecurityIdentifier(WellKnownSidType.BuiltinAdministratorsSid, null);
        var users = new SecurityIdentifier(WellKnownSidType.BuiltinUsersSid, null);
        security.AddAccessRule(new FileSystemAccessRule(system, FileSystemRights.FullControl, inheritance,
            PropagationFlags.None, AccessControlType.Allow));
        security.AddAccessRule(new FileSystemAccessRule(administrators, FileSystemRights.FullControl, inheritance,
            PropagationFlags.None, AccessControlType.Allow));
        security.AddAccessRule(new FileSystemAccessRule(users, FileSystemRights.Read, inheritance,
            PropagationFlags.None, AccessControlType.Allow));
    }
}
