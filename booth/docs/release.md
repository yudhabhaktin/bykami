# Booth releases: packaging, signing and owner runbook

Scope: Stage 6c-1a — signer tool `booth/tools/Bykami.Booth.Sign`, manifest producer, and the `release` job in `.github/workflows/booth.yml`. The Supervisor updater (6c-1b), Launcher rollback, and installer/Assigned Access (6c-2) consume these artifacts later. Contract truth: `requirements.md` FR-OTA 1–4 and `plan.md` §8.2–8.5.

## Version and tag scheme

- `booth/version.txt` holds `MAJOR.MINOR` (currently `1.0`).
- The release version is `<version.txt>.<github.run_number>`, e.g. `1.0.123`. It must be strict `major.minor.patch` (`^[0-9]+\.[0-9]+\.[0-9]+$`); the workflow fails clearly otherwise, and the manifest tool also rejects non-canonical forms such as `1.0.01`.
- Tag and release title: `booth-v<version>`. The `booth-` prefix keeps these releases separate from `agent-*` and `api-*`.
- Releases are published with `--latest=false`, so they never take over the repo's "latest" release.

## Assets

| Asset | Content |
|---|---|
| `bykami-booth-<v>-win-x64.zip` | `app/` (App, self-contained win-x64, ReadyToRun), `supervisor/` (Supervisor, self-contained win-x64, ReadyToRun), `launcher/` (Launcher, Native AOT) |
| `bykami-booth-<v>.manifest.json` | Signed manifest JSON (below) |
| `bykami-booth-<v>.manifest.sig` | Standard base64 text of the 64-byte IEEE-P1363 ECDSA P-256 signature |

The API release poller (`api/internal/releases`) consumes exactly these three asset names and the `booth-v*` tag.

### Zip method

The `Package release zip` step builds the archive with .NET `ZipArchive`:

- Entry names are forward-slash paths relative to the staged layout: `app/...`, `supervisor/...`, `launcher/...` (no leading slash, no directory-only entries).
- Entries are sorted ordinal by entry name (`SortedDictionary<string,string>` with `StringComparer.Ordinal`).
- Every entry carries the same fixed UTC timestamp (`2000-01-01T00:00:00Z`) and optimal deflate compression, so the same staged inputs produce the same ordering and timestamps.

Publish commands used by the job:

```powershell
dotnet publish booth/src/Bykami.Booth.App/Bykami.Booth.App.csproj -c Release -r win-x64 --self-contained true -p:PublishReadyToRun=true -o stage/app
dotnet publish booth/src/Bykami.Booth.Supervisor/Bykami.Booth.Supervisor.csproj -c Release -r win-x64 --self-contained true -p:PublishReadyToRun=true -o stage/supervisor
dotnet publish booth/src/Bykami.Booth.Launcher/Bykami.Booth.Launcher.csproj -c Release -r win-x64 --self-contained true -p:PublishAot=true -o stage/launcher
```

## Manifest

```json
{
  "type": "release",
  "product": "bykami-booth",
  "version": "1.0.123",
  "commit": "<40-hex git sha>",
  "created_at": "2026-12-19T13:00:00.000000+00:00",
  "min_secure_version": "0.0.1",
  "hal_version": 1,
  "requires": { "windows_build_min": 22621 },
  "files": [
    { "name": "bykami-booth-1.0.123-win-x64.zip", "size": 71234567, "sha256": "<64 lower hex>" }
  ],
  "migrations": ["0001_sessions_and_photos.sql", "1005_ui_state.sql"],
  "launcher_sha256": "<64 lower hex>"
}
```

- `migrations` is the sorted list of `*.sql` filenames under `booth/src/Bykami.Booth.Core/Migrations/`.
- `launcher_sha256` is the SHA-256 of the published `Bykami.Booth.Launcher.exe`.
- `created_at` is UTC ISO-8601; hashes are lower-case 64-hex; there is exactly one `files` entry named `bykami-booth-<version>-win-x64.zip`.
- `min_secure_version` comes from `BOOTH_MIN_SECURE_VERSION` (repository or environment variable/secret) and defaults to `0.0.1` when unset. It must be `<= version`; the tool refuses otherwise.

### Signing and verification

- Algorithm: ECDSA P-256, SHA-256, IEEE P1363 fixed-field concatenation (64 bytes: `r || s`).
- Signed message: the exact manifest file bytes prefixed with `"bykami-booth-manifest-v1\n"`.
- The `.sig` asset is standard base64 text (optional trailing newline) of those 64 bytes.
- The signer writes the exact manifest bytes it hashes; re-formatting the manifest after signing invalidates it.
- `Core.Updates.Verify` verifies the signature and validates every manifest field, version match, and zip name; the API poller verifies the same signature and checks `type=release`, `product=bykami-booth`, `version`, `min_secure_version <= version`, one zip file with positive size, and a 32-byte SHA-256.

## Signer tool

```powershell
# Generate a P-256 private key (PKCS#8 PEM). Owner/offline use only; never commit it.
dotnet run -c Release --project booth/tools/Bykami.Booth.Sign -- genkey --out <key.pem>
# Print the SPKI PUBLIC KEY PEM for BOOTH_RELEASE_PUBKEY / the installer.
dotnet run -c Release --project booth/tools/Bykami.Booth.Sign -- pubkey --key <key.pem>
# Build a manifest from the zip and published launcher exe.
dotnet run -c Release --project booth/tools/Bykami.Booth.Sign -- manifest --version 1.0.123 --commit <sha> --zip bykami-booth-1.0.123-win-x64.zip --launcher stage/launcher/Bykami.Booth.Launcher.exe --min-secure 0.0.1 --out bykami-booth-1.0.123.manifest.json
# Sign the exact manifest bytes.
dotnet run -c Release --project booth/tools/Bykami.Booth.Sign -- sign --manifest bykami-booth-1.0.123.manifest.json --key <key.pem> --out bykami-booth-1.0.123.manifest.sig
# Verify with the public key PEM.
dotnet run -c Release --project booth/tools/Bykami.Booth.Sign -- verify --manifest bykami-booth-1.0.123.manifest.json --sig bykami-booth-1.0.123.manifest.sig --pubkey <pub.pem>
# Self-contained check used by the portable CI job (ephemeral key, no secrets).
dotnet run -c Release --project booth/tools/Bykami.Booth.Sign -- self-test
```

Errors go to stderr with a non-zero exit code; private keys are never printed or logged. The signer uses only in-box cryptography/JSON plus the `Core` project reference.

## Release job and GitHub setup

- Job `release` (`Release booth`) in `.github/workflows/booth.yml` runs on `windows-2025`, `needs: [portable, windows]`, and only when `github.ref == 'refs/heads/main'` and the event is `push` or `workflow_dispatch`. It is skipped on pull requests and non-main pushes.
- `environment: release` is the approval gate. Required reviewers live on that environment; the job cannot start until approved.
- Required secret: `BOOTH_RELEASE_KEY` in environment `release`, containing the PKCS#8 PEM private key. The signing step writes it to a temp file from the step environment, passes the path to `sign`, and removes the file in `finally`; it is never echoed.
- Optional release floor: `BOOTH_MIN_SECURE_VERSION` (repository/environment variable or secret). If unset, the workflow uses `0.0.1`.
- Permissions: workflow and PR jobs are `contents: read`; only the `release` job has `contents: write`. Actions are pinned to commit SHAs; checkout and setup-dotnet reuse the existing pins. No `pull_request_target`.
- `portable` runs the signer `self-test` on every PR, so manifest/verify breakage is caught without any secret.

## Owner runbook

1. **Environment**: ensure the GitHub environment `release` has the owner as a required reviewer (the API/agent workflows already use this environment; the booth release job adds its own secret).
2. **Generate the release keypair once** on a trusted machine, outside the repo:
   `genkey --out <secure path>` then `pubkey --key <key path>`.
3. **Store the secret**: put the private key (the full PKCS#8 PEM, including begin/end lines) into the `release` environment secret `BOOTH_RELEASE_KEY`. Never commit it, paste it into an issue/PR, or leave it on a runner.
4. **Distribute the public key**: set the API environment variable `BOOTH_RELEASE_PUBKEY` to the SPKI public key PEM printed by `pubkey`. The same public key is later compiled into Supervisor/Launcher and embedded in `install-booth.ps1` (FR-OTA 2; not part of this stage). Do not put the private key in the API or booth.
5. **Optional floor**: set `BOOTH_MIN_SECURE_VERSION` to the minimum version booths must not downgrade below. Leave unset to use `0.0.1`.
6. **Cut a release**: land the change on `main` touching `booth/**` (or run `workflow_dispatch` on `main`), wait for `portable` and `windows`, then approve the `release` environment job. It publishes tag `booth-v<v>` and the three assets with `--latest=false`.
7. **Verify**: download the manifest and `.sig` and check with `Bykami.Booth.Sign verify` (or the future installer), confirm the API poller ingests it within its 10-minute cycle, then assign the version to `pilot` (one booth) and only later `stable` after 72 h clean. `urgent` is false for normal releases.
8. **Key rotation** (plan §8.3): ship Supervisor code trusting both old and new public keys before switching `BOOTH_RELEASE_KEY`; the signatures remain bound to `min_secure_version` and the approved environment.

No release is published from a pull request branch; PR runs must show `release` as skipped.
