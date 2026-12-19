// Release manifest verification key (ECDSA P-256 public key, SPKI PEM).
// Filled from the owner key generated with `Bykami.Booth.Sign genkey`
// (see booth/docs/release.md). The private key stays in the GitHub `release`
// environment secret BOOTH_RELEASE_KEY and on the owner machine only.
// Keep this file identical to booth/src/Bykami.Booth.Supervisor/ReleaseKeys.cs,
// and keep the same key in the API's BOOTH_RELEASE_PUBKEY environment variable
// and the installer.
namespace Bykami.Booth;

public static class ReleaseKeys
{
    public const string ReleasePublicKeyPem =
        "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEfPXq5QkTlXPBZUT/9WbUirc8wZiY\n63sMCeoR3UKdGIB7pZup4YkiTQ5wgwmFIo4uGTyZyDySDW/JcXHTB1Dbwg==\n-----END PUBLIC KEY-----\n";
}
