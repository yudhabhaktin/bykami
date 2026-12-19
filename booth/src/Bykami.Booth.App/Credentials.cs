using System.IO;
using System.Security.Cryptography;
using System.Text.Json;
using Bykami.Booth.Core.Cloud;

namespace Bykami.Booth.App;

/// <summary>Reads the Supervisor's LocalMachine DPAPI credential blob.</summary>
internal static class CredentialFile
{
    public static BoothCredential? Load(string root)
    {
        if (!OperatingSystem.IsWindows()) return null;
        string path = BoothCredential.PathFor(root);
        if (!File.Exists(path)) return null;
        byte[]? plain = null;
        try
        {
            byte[] encrypted = File.ReadAllBytes(path);
            plain = ProtectedData.Unprotect(encrypted, null, DataProtectionScope.LocalMachine);
            return BoothCredential.Parse(plain);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or CryptographicException
            or InvalidDataException or ArgumentException or JsonException or FormatException)
        {
            return null;
        }
        finally
        {
            if (plain is not null) CryptographicOperations.ZeroMemory(plain);
        }
    }
}
