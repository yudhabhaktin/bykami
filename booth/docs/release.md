# Booth releases: packaging, signing and owner runbook

Scope: Stage 6c-1a (signer tool `booth/tools/Bykami.Booth.Sign`, manifest producer, and the `release` job in `.github/workflows/booth.yml`) and Stage 6c-1b1 (the Launcher, Supervisor `--self-test`, and the release-key placeholder). The Supervisor updater state machine (6c-1b2) and installer/Assigned Access (6c-2) consume these artifacts later. Contract truth: `requirements.md` FR-OTA 1–6 and `plan.md` §8.2–8.8.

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

## Launcher

`Bykami.Booth.Launcher` is the small Native AOT stub (`net10.0`, `PublishAot=true`, no extra packages). The release zip carries it as `launcher/Bykami.Booth.Launcher.exe`; the installer (6c-2) copies it to the Booth root, `C:\Program Files\Bykami\Booth\Bykami.Booth.Launcher.exe` (plan §8.8, D12). It has no business logic and changes rarely.

- **Booth root.** By default the root is the directory containing the installed Launcher (`Booth\`, which holds `state\`/`versions\`). When run from a staged subfolder such as the zip's `launcher/` folder, the parent holding `state\` or `versions\` is used; if neither has them, the Launcher's own directory is used (so a fresh install reports the missing pointer under `Booth\state\current-version`, not a parent). `--booth-root <dir>` (also `--booth-root=<dir>`) overrides the root for tests and CI. The Launcher consumes `--booth-root`, `--rollback`, `--self-test`, and `--version`; everything else is forwarded to the App.
- **Normal run.** Reads `<root>\state\current-version` (UTF-8, trimmed) and requires a strict canonical `major.minor.patch` (`1.2.3`; no leading zeros, fewer/more parts, prerelease tags, or paths). Missing or invalid content is an error on stderr with a non-zero exit and no guessing. It starts `<root>\versions\<v>\app\Bykami.Booth.App.exe` by its real path (working directory = that `app\` directory), forwards the non-launcher args (for example `--root`, `--dev`, `--pipe-name`) with exact argument boundaries, waits for exit, and exits with the App's exit code. Assigned Access restarts the Launcher; the App's own restart path re-execs the App. A missing App executable or failed start also prints stderr and exits non-zero.
- **`--rollback` (SCM failure action).** If the Supervisor service cannot recover, the SCM failure action runs `Bykami.Booth.Launcher.exe --rollback` as LOCAL SYSTEM (plan §8.6 step 9). The Launcher reads `<root>\state\update.json` and takes `previous`; preconditions are: the file exists and is a JSON object, `previous` is a string holding a strict `major.minor.patch` version, and `<root>\versions\<previous>\supervisor\Bykami.Booth.Supervisor.exe` exists. If any precondition fails, it prints stderr, exits 1, and touches nothing. Otherwise, on Windows, it:
  1. atomically writes `<root>\state\current-version` = `previous` (write a temp file in `state\`, then rename it with `MoveFileExW(REPLACE_EXISTING | WRITE_THROUGH)`);
  2. calls `OpenSCManager` / `OpenService("BykamiBooth")` / `ChangeServiceConfig` with `lpBinaryPathName = "\"<root>\versions\<previous>\supervisor\Bykami.Booth.Supervisor.exe\""` and every other config field `SERVICE_NO_CHANGE`;
  3. calls `StartService` if the service is not already running, then exits 0.
  The path is quoted because the default Program Files root contains a space. All Win32 calls are guarded by `OperatingSystem.IsWindows()`; on other platforms the Launcher still builds, and `--rollback` fails after validating preconditions without writing the pointer.
- **`--self-test`.** Creates a temp layout and exercises root resolution/forwarding, current-version parsing (trim, BOM, invalid forms), atomic pointer writes, and rollback precondition/plan handling with a fake service callback (no Win32 calls). Prints `self-test: ok` and exits 0; any failure prints stderr and exits 1. It never reads the real Booth root.
- **`--version`.** Prints the Launcher's own version from `LauncherInfo.Version`, currently `1.0.0`. This is the stable stub version, independent of the release version (`version.txt` + run number); the manifest identifies the shipped Launcher by `launcher_sha256`. Bump `LauncherInfo.Version` only when the stub changes.
- The Launcher modes `--self-test`, `--rollback`, and `--version` are mutually exclusive.

## Release key placeholder

The release public key (ECDSA P-256, SPKI PEM printed by `Bykami.Booth.Sign pubkey`) lives as an identical placeholder in both:

- `booth/src/Bykami.Booth.Supervisor/ReleaseKeys.cs`
- `booth/src/Bykami.Booth.Launcher/ReleaseKeys.cs`

Each file holds `public const string ReleasePublicKeyPem = "";`. The owner fills both identical files (same key) after generating the keypair, and puts the same public key in the API environment variable `BOOTH_RELEASE_PUBKEY` and the installer (`install-booth.ps1`, Stage 6c-2). Until the placeholder is filled, the Supervisor updater (Stage 6c-1b2) must fail closed and refuse to verify/install releases; the private key exists only in the GitHub `release` environment secret `BOOTH_RELEASE_KEY` (never in the repo, API, or booth). Key rotation follows plan §8.3: ship code trusting both old and new public keys before switching the secret. CI self-tests only require the constant to be empty or an SPKI public key PEM.

## Supervisor `--self-test`

`Bykami.Booth.Supervisor.exe --self-test --root <root>` (when the first argument is `--self-test`) runs without starting the host or opening the pipe:

1. Creates a temp directory; if `<root>\booth.db` exists, copies it there with a shared read (so a live App's WAL database can be copied without locking it). WAL and pre-migration backups are disabled on the temp copy.
2. Opens the copy with `Bykami.Booth.Core.Store.Open(..., enableWal: false, backupBeforeMigrate: false)`, which applies the embedded migrations. The real `<root>\booth.db`, WAL files, and `backups\` are never touched.
3. Loads `DeviceSettings.Load(root)` and validates the resolved `SupervisorOptions` (`SupervisorOptions.Validate()`), using the same invalid-`api_base_url` fallback as normal startup.
4. Prints exactly `self-test: ok` and exits 0; any exception prints stderr and exits 1. The temp directory is removed in all cases, and nothing requires a console (so it works as LOCAL SYSTEM from the service/updater).

The updater's step 4 runs this before any swap (plan §8.6), and the `windows` CI job runs it against the built Supervisor exe. WAL/backup-free operation on the temp copy is provided by the optional `enableWal` and `backupBeforeMigrate` arguments of `Core.Store.Open` (default `true` for every existing caller).

## Release job and GitHub setup

- Job `release` (`Release booth`) in `.github/workflows/booth.yml` runs on `windows-2025`, `needs: [portable, windows]`, and only when `github.ref == 'refs/heads/main'` and the event is `push` or `workflow_dispatch`. It is skipped on pull requests and non-main pushes.
- `environment: release` is the approval gate. Required reviewers live on that environment; the job cannot start until approved.
- Required secret: `BOOTH_RELEASE_KEY` in environment `release`, containing the PKCS#8 PEM private key. The signing step writes it to a temp file from the step environment, passes the path to `sign`, and removes the file in `finally`; it is never echoed.
- Optional release floor: `BOOTH_MIN_SECURE_VERSION` (repository/environment variable or secret). If unset, the workflow uses `0.0.1`.
- Permissions: workflow and PR jobs are `contents: read`; only the `release` job has `contents: write`. Actions are pinned to commit SHAs; checkout and setup-dotnet reuse the existing pins. No `pull_request_target`.
- `portable` runs the signer `self-test` and the portable `Bykami.Booth.Launcher.Tests` suite on every PR, so manifest/verify and Launcher logic breakage is caught without any secret.
- `windows` publishes the Launcher for `win-x64` with Native AOT and runs `Bykami.Booth.Launcher.exe --self-test` and `--version` from the publish output, then runs the built `Bykami.Booth.Supervisor.exe --self-test --root <temp>`; it also runs the Launcher and Supervisor tests. The `release` job uses the same Launcher publish command (`-p:PublishAot=true`).

## Owner runbook

1. **Environment**: ensure the GitHub environment `release` has the owner as a required reviewer (the API/agent workflows already use this environment; the booth release job adds its own secret).
2. **Generate the release keypair once** on a trusted machine, outside the repo:
   `genkey --out <secure path>` then `pubkey --key <key path>`.
3. **Store the secret**: put the private key (the full PKCS#8 PEM, including begin/end lines) into the `release` environment secret `BOOTH_RELEASE_KEY`. Never commit it, paste it into an issue/PR, or leave it on a runner.
4. **Distribute the public key**: set the API environment variable `BOOTH_RELEASE_PUBKEY` to the SPKI public key PEM printed by `pubkey`. Put the same key into both identical `ReleaseKeys.ReleasePublicKeyPem` placeholders (`booth/src/Bykami.Booth.Supervisor/ReleaseKeys.cs` and `booth/src/Bykami.Booth.Launcher/ReleaseKeys.cs`) and later embed it in `install-booth.ps1` (6c-2). Do not put the private key in the API or booth. The updater fails closed while the placeholder is empty.
5. **Optional floor**: set `BOOTH_MIN_SECURE_VERSION` to the minimum version booths must not downgrade below. Leave unset to use `0.0.1`.
6. **Cut a release**: land the change on `main` touching `booth/**` (or run `workflow_dispatch` on `main`), wait for `portable` and `windows`, then approve the `release` environment job. It publishes tag `booth-v<v>` and the three assets with `--latest=false`.
7. **Verify**: download the manifest and `.sig` and check with `Bykami.Booth.Sign verify` (or the future installer), confirm the API poller ingests it within its 10-minute cycle, then assign the version to `pilot` (one booth) and only later `stable` after 72 h clean. `urgent` is false for normal releases.
8. **Key rotation** (plan §8.3): ship Supervisor code trusting both old and new public keys before switching `BOOTH_RELEASE_KEY`; the signatures remain bound to `min_secure_version` and the approved environment.

No release is published from a pull request branch; PR runs must show `release` as skipped.
