// Release manifest verification key (ECDSA P-256 public key, SPKI PEM).
// Placeholder: the owner fills ReleasePublicKeyPem after generating the key
// with `Bykami.Booth.Sign genkey` (see booth/docs/release.md). The updater
// fails closed while this is empty.
// Keep this file identical to booth/src/Bykami.Booth.Supervisor/ReleaseKeys.cs,
// and keep the same key in the API's BOOTH_RELEASE_PUBKEY environment variable
// and the installer.
namespace Bykami.Booth;

public static class ReleaseKeys
{
    public const string ReleasePublicKeyPem = "";
}
