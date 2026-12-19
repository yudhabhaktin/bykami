# bykami booth: native Windows (.NET) client, implementation plan

- **Date:** 2026-12-19 (WIB). **Scope:** replace `agent/` (Go) and `apps/kiosk/` (React in Chrome) on the booth PC with a native .NET application. `api/` (Go, SQLite, 2 GiB Singapore VPS) stays as the backend.
- **Status:** planning record produced before implementation started (main at 7cdd997).
- **Evidence labels:** **[V]** verified today from a cited source or from repo code; **[A]** assumed or unverified (it says what would settle it); **[HIL]** only real hardware can settle it; **OPEN** is the owner's call, and the recommended option is listed first.
- Sources are numbered `[S#]` and listed in §15. Repo facts cite paths.

---

## 0. Recommendation in one page

1. **Build it as two processes plus a stub, not one and not three.**
   - `Bykami.Booth.App` is WPF. It runs in the kiosk user's desktop session and owns the UI, the domain logic, `booth.db`, every device driver and the data-plane cloud calls.
   - `Bykami.Booth.Supervisor` is a LocalSystem Windows service. It owns the control plane: enrollment, heartbeat, remote commands, updates, watchdog and rollback.
   - `Bykami.Booth.Launcher` is a ~150-line Native AOT stub at a stable path. Assigned Access starts it, and it starts the current App version.
   - Hardware lives in the user session because that is the documented, supported context for GDI printing, webcams and the Canon SDK. Session 0 is the unverified one ([S20]).
2. **UI framework: WPF on .NET 10 LTS**, self-contained, win-x64, ReadyToRun. .NET 10 GA was 2025-11-11 and support ends 2028-11-14. .NET 11 is STS and ends on the *same* date, so it buys nothing ([S1] [V]). WinUI 3 is not chosen (§2 D2).
3. **Keep the data model byte-for-byte.**
   - Port the Go agent's SQLite migrations under their *exact* filenames, including the two `0003_*` files. Go and .NET can then open each other's `booth.db`.
   - All new migrations are additive, and their names start with `1xxx_`. Go ignores names it doesn't know (`agent/internal/store/store.go:70-109` [V]).
4. **One imaging path for preview and print: SkiaSharp** (MIT). "Preview = print" then holds because both run the same code, not two implementations kept in sync. The GIF quantizer and encoder are ported from Go. No ImageSharp (licence) and no Magick.NET (weight) (§2 D5).
5. **Camera: Canon EDSDK is the primary driver**, P/Invoke on a dedicated STA thread.
   - The fallback without the SDK is the existing hot-folder ingest plus a USB relay into the RS-60E3 jack. That covers EOS Utility, other brands' tether apps, or any tool that drops files.
   - Webcams use WinRT `MediaCapture`.
   - gphoto2/Zadig is dropped on Windows. It fights the Canon driver for the device.
6. **Canon's licence forbids what the current release pipeline would do.**
   - The licence allows distribution only "as part of the Developer Software to end-users", object code only, only in the applicant's country, with a confidentiality clause ([S8] [V]).
   - The repo and its GitHub Releases are **public**. EDSDK DLLs and EDSDK-derived bindings must not go into the public repo or public releases.
   - Fix: a private vendor repo builds a signed "vendor pack", and the API serves it only to enrolled booths (§2 D13, **OPEN Q14**).
7. **Printer: Windows spooler through GDI**, ported from `agent/internal/printer/spooler*.go`, with the same two-queue cut design.
   - Plus: persist the spool job id that `StartDoc` returns, so a restarted App reattaches to the job instead of marking it failed.
   - Ask DNP for its SDK in parallel. Only the SDK can read the ribbon's RFID counter ([S13]).
8. **Payments move behind the API.** The API holds the Xendit keys and creates the dynamic QRIS charge. Xendit's webhook marks it paid, and the booth *polls the API*.
   - This keeps the existing rule: settlement is pulled, never pushed.
   - The only network calls on the customer path are payment create and payment status, both *before* the shutter unlocks. Shoot → print → done never touches the network.
9. **Each booth gets its own revocable bearer token from a one-time enrollment code.** It replaces the shared `BYKAMI_BOOTH_TOKEN`, which keeps working on `/v1/booth/frames*` until cutover.
   - Every booth request sends `Bykami-Booth-Version`. The design doc says this already happens; it does not (grep [V]).
10. **The API is the control plane; GitHub Releases is the data plane.**
    - The API polls GitHub (one server, well under 60 req/h unauthenticated [S14]). It verifies each release manifest and tells each booth which version it should run.
    - Booths never call `api.github.com`, so there are no per-IP limits, no pagination, and no dependence on the unordered list order ([S15] [V]). They download assets from `github.com/.../releases/download/<tag>/...`.
11. **Updates: our own updater.** The design is a side-by-side `versions\<v>\` directory, a signed manifest, a self-test before the swap, a swap only when idle, a probation period, automatic rollback and a crash-loop guard. MSIX, App Installer and Velopack were evaluated and rejected (§8.1).
    - **New signing key: ECDSA P-256**, not the existing ed25519 key. .NET, Go's standard library and Windows PowerShell 5.1 can all verify it with no extra component, so the installer can finally check signatures. The current one admits it can't (`deploy/booth/install-booth.ps1` [V]).
    - The signature covers the version and a minimum secure version, which closes the replay/downgrade gap in today's scheme.
12. **Kiosk lockdown on Windows 11 Pro: Assigned Access in single-app mode with a desktop app** (`v4:ClassicAppPath`) and a managed auto-logon account.
    - Microsoft lists Pro as supported ([S2] [S3] [V]). Shell Launcher is Enterprise/Education/IoT only ([S4] [V]).
    - Pro behaviour with a Win32 app (auto-restart, child process) is **[HIL]**. A fallback is designed.
13. **Config is split.** Hardware facts are device-local and editable offline behind a staff/technician PIN. Business settings are cloud-managed, versioned and applied only when idle: outlet, hours, catalog and prices, features, texts, PIN hashes, update channel.
14. **Effort:** roughly 16–27 person-weeks for one experienced C#/WPF developer, plus a 2–4 week pilot (§10). This is a full rewrite of ~12.3k lines of Go and ~2.8k lines of TSX (`wc -l` [V]). Confirm before starting (**OPEN Q1**).

---

## 1. Ground truth from the repo (as of 2026-12-19)

| Fact | Evidence |
|---|---|
| The booth is built but not live. Payment and capture are simulated. The DNP spooler has never met an RX1HS, there is no relay, no heartbeat and no per-booth identity, and OTA is unproven on Windows. | `STATUS.md` (reviewed 2026-08-10) [V] |
| No commits to `agent/`, `apps/kiosk/` or `deploy/booth/` since 2026-09-14 (`eb0ef88`). | `git log` [V] |
| Go agent: 12,260 lines of non-test Go, 8,692 lines of tests, 253 `func Test`. Kiosk: 2,819 lines of TS/TSX. | `wc -l`, grep [V] |
| No live payment provider exists anywhere. The agent has only the `sim` provider, the API has no Xendit code, and with no provider the kiosk shows "Bayar di kasir dulu, ya". | `agent/internal/payment/*`, grep `api/` [V] |
| Digital delivery does not work on a real booth: no tunnel, so `share_url` is empty, and no WhatsApp sender. | `apps/kiosk/src/screens/Delivery.tsx`, `agent/README.md` [V] |
| The OTA updater picks the newest `agent-*` release by `published_at` from the first page of 100. That list is unordered: the newest agent release sat at position 11, behind `api-*` releases. The signature covers only the asset's SHA-256, so it is not bound to a version. | `agent/internal/update/update.go`, `gh api` [V] |
| The API's booth surface is two read routes plus template reports, behind one shared bearer secret. `booth.go` says per-booth tokens become worth it "when there is a second outlet". | `api/internal/httpapi/booth.go:15-28` [V] |
| The console is server-rendered Go templates. Roles are `staffOnly`/`managerOnly`, and credential-minting actions use a re-auth plus single-use confirmation. | `api/internal/admin/admin.go:200-267`, `templates/` [V] |
| The outlet registry already exists: `attendance_outlets` (id, `code` 2–32, name, address, lat/long, geofence, `timezone` default `Asia/Jakarta`, `is_active`). | `api/internal/store/migrations/0014_attendance.sql` [V] |
| Strips: Go composes a 600×1800 strip, expects the cut queue's page to be 2×6 in (±8%), and feeds ⌈copies/2⌉ pages, assuming "the driver's cut makes the pair". | `agent/internal/printer/printer.go:64-66`, `spooler.go:157-171,214-229` [V] |
| `design/kiosk.md` rejected EDSDK because it meant cgo. That reason was Go-specific. Go can call DLLs without cgo (the spooler already does), and .NET P/Invoke is native. | `design/kiosk.md:165-192` [V] |
| The React filter preview already sets `color-interpolation-filters="sRGB"`, so there is no hidden preview/print colour bug to inherit. | `apps/kiosk/src/Filters.tsx:24` [V] |

---

## 2. Decision records

### D1. Runtime: .NET 10 LTS, self-contained, win-x64, ReadyToRun
- **Why:** LTS support runs to 2028-11-14 ([S1] [V]). .NET 11 (STS, GA 2026-11-10) ends the same day, so the older, better-tested LTS wins. Plan the hop to .NET 12 LTS in 2028.
- Self-contained means nothing is installed on the booth, and the runtime version ships and rolls back with the app. ReadyToRun cuts cold start after every Assigned Access restart.
- WPF does not support IL trimming, so expect a ~60–90 MB zip. That is acceptable at ≤ weekly releases. **[A]** Measure in Phase 6.
- **Rejected:**
  - Framework-dependent: needs a shared runtime install, and the runtime version is not rolled back with the app.
  - Single-file publish: WPF native-library extraction quirks for little gain.

### D2. UI: WPF
- **Why:**
  - Trivially unpackaged and self-contained, which matches D11.
  - Ships in the .NET 10 LTS box.
  - Projects compile on macOS and Linux with `EnableWindowsTargeting=true` (compile only [S27] [V]). The owner's Mac and an ubuntu CI job can type-check the UI.
  - The screens are buttons, grids, a QR code, a 30 fps preview image and simple transitions. WPF covers all of it.
- **Rejected:**
  - **WinUI 3** (Windows App SDK 2.x; 2.0 GA 2026-04-29, patch 2.4.0 on 2026-08-13 [S24] [V]). It adds a second release train to track, a heavier unpackaged story, and no `CaptureElement` (camera preview goes through `MediaPlayerElement` [S25] [V]). Building on Windows only is **[A]**. Its real advantages are `CharacterSpacing`, Composition animations and modern controls; none of them is needed here.
  - **WebView2 shell around the existing React kiosk:** keeps two languages, the localhost HTTP surface and the Go core. That is a different project, the "evolve Go" alternative (§13.1).
  - **Avalonia:** cross-platform buys nothing on a Windows-only booth.
- **Known deviation:** WPF `TextBlock` has no letter-spacing. The −1px/−0.5px heading tracking in `styles.css` is dropped, which is visually minor.

### D3. Process model: App (user session) + Supervisor (service) + Launcher (AOT stub)
- **Why the App holds the core and the hardware:**
  - Microsoft says GDI printing from a service needs explicit user-context setup, and GDI+/`System.Drawing` are unsupported there ([S20] [V]).
  - The XPS Print API is deprecated in favour of a desktop-scoped API ([S21] [V]).
  - `MediaCapture` and EDSDK in session 0 are unverified **[A]**.
  - An interactive desktop process is the normal, supported context for all three.
- **Why the Supervisor exists:**
  - Installs into Program Files need elevation.
  - Rollback and the crash-loop guard must not depend on the App being healthy.
  - The cloud needs a lifeline that says "the App is down".
- **Why the Launcher exists:** see the hazard in D11. A process started through a path that later moves can lazily load the *next* version's DLLs. The Launcher is the stable entry point for Assigned Access. It resolves the current version and starts the real exe by its real path.
- **Rejected:**
  - Core in the service with a thin UI: puts every hardware unknown into session 0, and adds IPC to every screen.
  - A separate device-host process for EDSDK: crash isolation is real, but every live-view frame (~30 fps JPEG) and capture event would cross IPC.
  - **Escalation trigger:** move the Canon driver out of process only if the soak shows ≥ 1 EDSDK-attributed crash per 1,000 sessions, or hangs that can't be recovered in-process. The HAL is async and serialisable-friendly so that move stays cheap.

### D4. Storage: adopt `booth.db` as is
- Same path (`%ProgramData%\Bykami\booth\booth.db`), same pragmas (WAL, `synchronous=NORMAL`, `foreign_keys=ON`, `busy_timeout=5000`) and a single writer. Same file layout: `hot/ sessions/ unassigned/ derived/ sheets/ clips/ frames/` (`agent/cmd/bykami-agent/main.go:344,810` [V]).
- Migration rules are in §3.5.
- **Why:** rollback to the Go agent and to older native versions stays possible, and every invariant encoded as a CHECK, a trigger or a partial unique index carries over for free.

### D5. Imaging: SkiaSharp for compose, preview and derivatives; GIF ported from Go
- SkiaSharp 3.119.4 (2026-05-25, MIT; 3.119.2 was a security-hardening release [S29] [V]). A 4.x line exists (4.151.1, Aug 2026); whether it is stable is **[A]**.
- The 4×5 colour matrix goes through `SKColorFilter.CreateColorMatrix`. **[A]** Skia's native API takes translations on a 0–1 scale; old SkiaSharp docs say 0–255 ([S30]). Go's matrices already use 0–1. A one-line golden test with the `pudar` filter settles it in Phase 2.
- Resampling: `SKCubicResampler.CatmullRom`, matching `derive`. EXIF is stripped by re-encoding.
- **Orientation [HIL]:** Go ignores EXIF orientation. Settle the camera mount and the "auto rotate" setting on the bench, then apply one policy everywhere.
- **GIF:** port `agent/internal/clip/quantize.go` (median cut, 255 colours plus transparency, still threshold 8) and write a GIF89a/LZW encoder. That is ~400 lines including tests.
- **Rejected:**

| Library | Why not |
|---|---|
| ImageSharp | Six Labors Split License: free as a direct dependency only for for-profits under US$1M annual gross revenue ([S31] [V]). That condition doesn't belong on a franchise business. |
| Magick.NET | Heavy native payload and the ImageMagick CVE cadence, just for GIF encoding. |
| System.Drawing.Common | Windows-only since .NET 6, GDI+, poor GIF palette. **[A]** Not re-fetched. |
| WPF `GifBitmapEncoder` | No animation metadata. **[A]** |

### D6. Camera strategy
- **Primary: `canon-edsdk`.**
  - EDSDK 13.21.10 (dated 03/08/2026); 13.20.21 (12/05/2026) added the R6 Mark III.
  - Windows 10/11 32- and 64-bit; C# samples since 13.9.10. Free, but it requires an application from a **legally registered entity**; Indonesia is eligible and replies take 2–4 weeks ([S6] [S7] [V]).
  - **The EOS 200D is not named in the release notes.** The 200D II/250D was added in 13.10.20 ([S6] [V]).
  - USB live view on the 200D at 960×640 is proven by Dragonframe ([S10] [V]), and Canon's own tethering software lists the "EOS REBEL SL2/200D" ([S37] [V]).
  - So 200D support in today's SDK is **likely but [HIL]** (**OPEN Q3**).
- **Fallback without the SDK: `hotfolder` capture plus a trigger.**
  - Trigger is `relay` (USB relay into the RS-60E3 jack), `http` (digiCamControl-style URL, already supported in Go) or `none`.
  - Files come from any tether tool. With the 200D, EOS Utility in remote-shooting mode auto-downloads shots fired by the relay.
  - This is also the **interim capture path while the EDSDK application is pending**.
- **Webcam: `webcam-mf`** via WinRT `MediaCapture` (TFM `net10.0-windows10.0.19041.0`), with no extra dependency.
- **Dropped: gphoto2 on Windows.** It needs Zadig's WinUSB driver, which is mutually exclusive with the Windows MTP/PTP driver that EDSDK and EOS Utility use. "Windows updates/Canon software can silently undo it" (`deploy/booth/README.md` [V]). The doctor *detects* a WinUSB-bound camera and says how to revert it.

### D7. Printer strategy
- `spooler` driver: a port of `spooler_windows.go`.
  - Steps: `CreateDC` → `StartDoc` → `StartPage` → `StretchDIBits` (HALFTONE + `SetBrushOrgEx`) → `EndPage`/`EndDoc`.
  - Page-size check ±8% in inches. Two queues, `DS-RX1` and `DS-RX1 cut`. Never fall back to the other queue.
  - Poll `GetJob` every 500 ms. Wait through stalls; the budget is pages × duration + 2 min. Give up by cancelling the spool job.
- **New:** store the `StartDoc` job id and queue name on `print_jobs`. On restart, reattach to a job still in the queue; mark it failed only if it is gone without being printed. This prevents the "interrupted → failed → reprinted" double print after a crash.
- **New:** use the printers' global *Printing Defaults*, not per-user preferences; the App runs as the kiosk user. Capture each queue's settings on the bench (`rundll32 printui.dll,PrintUIEntry /Ss`) and restore them at install (`/Sr`). **[HIL]** Confirm the driver-private 2-inch-cut setting survives the round trip.
- **Strip mode is a printer capability, settled on the bench [HIL]:**
  - (a) `DriverPairs2x6`: send a 2×6 page; the driver prints the pair. This is Go's assumption.
  - (b) `App4x6TwoUp`: send a 4×6 page with two strips side by side and turn on "2 inch cut". This is the procedure a DNP reseller documents ([S13] [V-secondary]).
  - Compose supports both. A per-printer setting picks one.
- **DNP SDK:** availability and licence unknown **[A]**. Only an SDK (or DNP's status app) reads the ribbon's RFID counter ([S13]). Until then the media ledger stays the source of truth, reconciled by hand at roll change (**OPEN Q25**).

### D8. Payments behind the API
- **Why:** the booth must never hold Xendit secrets, and the cloud must see every charge for reconciliation.
- **Xendit facts:**
  - `POST /qr_codes` with `type=DYNAMIC`, amount, `external_id`, `callback_url` and `expires_at`; the default expiry is 48 h if you don't set it.
  - The callback fires on **successful payment (not settlement)**. There are **no expired/failed callbacks** ([S34] [V]).
- **Hence:**
  - The API sets `expires_at` to the booth TTL (5 min, `payment.DefaultTTL`).
  - The booth runs its own monotonic countdown.
  - A webhook that arrives after expiry or cancel is recorded as `late`, needing a refund (**OPEN Q6**).
- **Payment providers are pluggable:** `qris-cloud`, `staff-unlock` (PIN plus reason, reconciled later; **OPEN Q5**) and `sim` (dev/CI only, with the existing "MODE UJI COBA" banner). EDC and cash would be future devices.

### D9. Identity: per-booth bearer token
- The enrollment code is single-use, 8 characters, valid for 60 minutes. Only managers can create one, with re-auth, following the operators pattern.
- The booth exchanges it once for `{booth_id, token}`. The server stores only a SHA-256 of the token, as `booth()` does today.
- The token is stored DPAPI-encrypted with **LocalMachine** scope in `%ProgramData%\Bykami\booth\secrets\credential.bin`, with ACL SYSTEM/Administrators full and Users read.
- **Threat accepted:** any local user on the booth can read it. Revocation is the answer.
- **Rejected for now:** TPM-backed keys and signed requests (HTTP Message Signatures). They add more code than the threat justifies at ≤ 20 booths.

### D10. Control plane in the API, packages from GitHub
- **Why:** the owner wants per-booth version pinning and rollback from the console (requirement 4). The API also shields booths from GitHub's per-IP limit (60/h unauthenticated [S14] [V]), which shared Indonesian CGNAT addresses would hit. It also hides list-order and pagination quirks ([S15] [V]).

### D11. OTA: own updater with versions and a launcher
- Full design in §8.
- **Hazard that drove it:** .NET resolves lazily loaded assemblies relative to the *path the process was started from*. A process started through a `current` junction that is then re-pointed can load the next version's DLLs mid-flight. So there are **no junctions**:
  - The Supervisor's service `ImagePath` points at `versions\<v>\…` and is changed with `ChangeServiceConfig`, an atomic registry write.
  - The App is started by the Launcher by its real path. The Launcher reads `state\current-version`, which is written atomically with `MoveFileEx(REPLACE_EXISTING|WRITE_THROUGH)`.

### D12. Kiosk lockdown
- Assigned Access single-app mode with `v4:ClassicAppPath` = `C:\Program Files\Bykami\Booth\Bykami.Booth.Launcher.exe` (desktop apps allowed via the v4 namespace, Windows 11 21H2+ per the version table).
- `<AutoLogonAccount/>` creates and manages a local standard user, and "If the kiosk app is closed, it automatically restarts" ([S2] [S3] [V]).
- **[HIL]** on Pro 24H2/25H2: Win32 auto-restart, the Launcher's child window showing, touch gestures blocked, and notification suppression.
- **Fallback A:** restricted-user (multi-app) mode with `rs5:AutoLaunch` of the Launcher, and allowed apps limited to `C:\Program Files\Bykami\Booth\*` ([S3] [V]).
- **Fallback B:** the Supervisor watchdog relaunches the App into the console session (`WTSQueryUserToken` + `CreateProcessAsUser`), with a per-user `Winlogon\Shell` replacement. Unofficial, but common on Pro.
- The configuration XML is applied through the MDM WMI Bridge, which **must run as SYSTEM** ([S5] [V]). The installer uses a one-shot SYSTEM scheduled task.

### D13. Canon licence compliance
- **The licence says ([S8] [V], Canon Singapore T&Cs):**
  - §2(b): object code only.
  - §2(c): "For use only within the country/region of application".
  - §3: distribution "only as part of the Developer Software to end-users for use … with Canon Digital Camera Products".
  - §4: no distribution to third parties otherwise.
  - §13: confidentiality.
  - §14: Singapore law.
- **Consequences:**
  - (1) No EDSDK DLLs in public GitHub Releases. They would be available worldwide to non-customers.
  - (2) No EDSDK headers, samples or hand-copied declarations in the public repo.
  - (3) Booths outside Indonesia need their own application. This matters for the franchise.
- **Design:**
  - A private repo, `bykami-vendor`, contains `Bykami.Booth.Devices.Canon` (P/Invoke and driver) plus the EDSDK DLLs.
  - Its CI builds a **vendor pack** (zip + manifest) signed with a separate **vendor key** (ECDSA P-256). That key's public half is embedded next to the release key, and it can only sign `type: vendor-pack`.
  - The pack is uploaded to the API through a manager-only console action and stored as a BLOB, as frames already are. It is served only at `GET /v1/booth/vendor/{name}/{version}` to authenticated booths.
  - The App loads the Canon driver through `AssemblyLoadContext` from `C:\Program Files\Bykami\Booth\vendor\canon-edsdk\<v>\` and pins the DLL path with `NativeLibrary.SetDllImportResolver`.
  - The public repo holds only the HAL interfaces. A HAL contract version guards plugin compatibility.
  - **Interim (Phase 5):** a technician copies the pack manually.

### D14. Outlet registry: reuse `attendance_outlets` (OPEN Q9)
- There is one physical store list. Booths reference `outlet_id`.
- Frames reports are keyed by an outlet *slug* (`booth.go:157` [V]). `attendance_outlets.code` only has a length check, so booth outlets need slug-shaped codes, validated in the console.

---

## 3. Target architecture

### 3.1 Processes

```
┌─────────────────────────── Booth PC · Windows 11 Pro x64 ──────────────────────────────────┐
│ Session 1 · kiosk user (Assigned Access, auto-logon)                                        │
│   Bykami.Booth.Launcher.exe (AOT, stable path) ──start/wait──▶ versions\<v>\Bykami.Booth.App │
│     WPF UI · domain · SQLite booth.db · ingest · imaging · HAL drivers · data-plane HTTP     │
│       ├─ EDSDK STA thread (own Dispatcher + message pump)                                   │
│       ├─ spooler/GDI print worker · serial relay · MediaCapture                             │
│       └─ named pipe \\.\pipe\bykami-booth (JSON lines) ─────────┐                          │
│ Session 0 · services                                            ▼                          │
│   versions\<v>\Bykami.Booth.Supervisor.exe  (service "BykamiBooth", LocalSystem)            │
│     enroll · heartbeat · commands · updater · watchdog · vendor packs · diagnostics         │
└──────────────┬───────────────────────────────────────────────┬──────────────────────────────┘
               │ HTTPS, Bearer <booth token>                    │ HTTPS, anonymous (asset download)
               ▼                                                ▼
   app.bykami.id  (Go API + SQLite)  ── polls/verifies ──▶ github.com releases  booth-v*
   admin.bykami.id (console, Go templates)        Xendit QRIS ◀── API only (keys never on booth)
```

| Component | Runs as | Owns | Must never |
|---|---|---|---|
| Launcher | kiosk user (Assigned Access) | resolving and starting the App version, mirroring its exit code; `--rollback` emergency mode (run by the SCM failure action) | contain business logic; change more than once a year |
| App | kiosk user | UI; `booth.db` (single writer); sessions, payments, takes, print queue, ledger; ingest; imaging; device drivers; config/frames/payments/events/uploads calls | write to Program Files; hold Xendit keys |
| Supervisor | LocalSystem | enroll; heartbeat (one per booth); commands; desired release; download/verify/stage/swap/rollback; App watchdog; vendor packs; diagnostics upload; credential writes | write to `booth.db` (it may open it read-only); interrupt a live session |

### 3.2 Inside the App
- **Generic Host:** `Microsoft.Extensions.Hosting` provides DI, configuration, logging and `BackgroundService`s. MVVM uses `CommunityToolkit.Mvvm`. Navigation is a state machine mirroring `App.tsx`'s `Step` (`attract|session|pay|frame|capture|review|delivery|done`), plus `closed`, `maintenance` and `operator`.
- **Workers** (ported cadences from `agent/cmd/bykami-agent/main.go`):

| Worker | Cadence |
|---|---|
| ingest | 500 ms poll |
| print queue | wake channel + 5 s tick |
| derive | batch |
| clip render | 1 per pass |
| purge | hourly + at start |
| framesync | 5 min, or immediately on a config/frames change |
| outbox | exponential backoff |
| payment poll | 2 s, only while the QR is on screen |
| device health probe | 30 s |

- **The UI never polls the core.** The React kiosk polled `/api/state` over HTTP; in-process this becomes observable state and events. The **localhost HTTP server disappears**, and with it the Host/Origin guard surface (`agent/README.md` security posture).
- **Persisted UI state** that lived in `localStorage` moves into SQLite: the photo-time deadline anchor and the per-session cut choice.

### 3.3 IPC: one named pipe
- Server: the Supervisor. Client: the App. Pipe name `bykami-booth`. JSON Lines, UTF-8, one object per line, field `t` for the type.
- **ACL:** SYSTEM and Administrators full; Users read/write; **deny NETWORK (S-1-5-2)** (`NamedPipeServerStreamAcl.Create`). The server also checks that the client image path is under `…\Booth\versions\`.

| Direction | `t` | Payload / meaning |
|---|---|---|
| App→Sup | `hello` | `{version, pid}` on connect |
| App→Sup | `status` | Every 5 s **posted from the UI dispatcher** (proves the UI thread is alive) and on every change: `{state: idle\|session\|printing\|maintenance\|closed, session_id?, live_since?, devices:[…], media:{…}, outbox:{…}, config_version}` |
| App→Sup | `ack` | `{id, status: done\|failed\|rejected, detail}` for relayed commands |
| App→Sup | `enroll` | `{code}`, typed by a technician in operator settings |
| Sup→App | `command` | `{id, kind: reload_config\|resync_frames\|clear_cache\|doctor}` |
| Sup→App | `config_available` | `{version}` (App fetches the config, applies it when idle) |
| Sup→App | `update_status` | `{state, target}`, shown on the operator screen |
| Sup→App | `exit` | `{reason: update\|restart}`. The App shows the maintenance screen, flushes, closes the DB and exits 0. |
| Sup→App | `enroll_result` | **Addition (Stage 6a-1):** `{ok, booth_id?, outlet?, error?}` reply to `enroll`. `outlet` is the API outlet object on success; `error` is the API message on failure. See `booth/docs/control-protocol.md`. |

- **Watchdog:** no `status` for 30 s → Supervisor kills the App → Launcher exits → Assigned Access restarts. The App resumes from DB state, the way the React kiosk resumed from `/api/state`.
- If the pipe is down or the App is hung, the Supervisor reads `booth.db` **read-only** (WAL allows it) to check `sessions.state IN ('awaiting_payment','open')`.

### 3.4 Session data flow (happy path)
1. **Idle → tap.** Pre-flight: camera `Ok`, printer `Ok`, media ≥ the package's sheets, open now (hours plus override), config loaded. Any failure shows the closed/maintenance screen. **Never take money the booth can't fulfil.**
2. **Package.** Local `sessions` row (`awaiting_payment`) plus a `payments` row (`pending`, 16 random bytes hex like Go). `POST /v1/booth/payments` with `Idempotency-Key`. The QR is shown with a countdown from the API's `expires_in`. Poll every 2 s.
3. Xendit → API webhook marks the charge `settled`. The booth's poll sees it → `MarkPaid` (session `open`) → outbox event. **No WAN from here on.**
4. **Frame → capture loop.**
   - Countdown 5 s, then 3 s (`Capture.tsx` constants) → `ICamera.CaptureAsync`.
   - The file lands atomically in `hot\` (`.part` then rename) and the driver nudges ingest.
   - Ingest checks size-stable + EOI, moves the file, then inserts the row, attributing it with the 20 s grace.
   - Derive → review thumbnail. The take limit counts landed rows (`session.MayFire`).
5. **Review.** Pick photos and a filter. The preview is rendered by **the same Skia pipeline** at screen resolution. Print → compose at 300 dpi from the originals → queue → spooler → `print_jobs` state → media `consume` on done; failed jobs consume nothing.
6. **Delivery** (if enabled) → consent → **done**. Reset after 12 s, session `closed`. Events and uploads leave through the outbox asynchronously.

### 3.5 Storage, migrations, compatibility
- **Port verbatim, same names, same order** (lexicographic, each in its own transaction, bookkeeping in `schema_migrations(name, applied_at)`):
  - `0001_sessions_and_photos.sql`, `0002_share_links.sql`, `0003_clips.sql`, `0003_reprints_and_cut.sql`, `0004_sheet_clips.sql`, `0005_access.sql`.
  - A Go-created DB is "fully migrated" to .NET and vice versa.
- **New, .NET-only migrations** (`1xxx_*.sql`; Go skips them):

| Migration | Adds |
|---|---|
| `1001_spool_job.sql` | `print_jobs.spool_job_id INTEGER NULL`, `print_jobs.queue TEXT NULL` |
| `1002_config_snapshot.sql` | `config_snapshots(version INTEGER PRIMARY KEY, body TEXT NOT NULL, fetched_at INTEGER NOT NULL, applied_at INTEGER)` |
| `1003_outbox.sql` | `outbox(id TEXT PRIMARY KEY, kind TEXT NOT NULL, payload TEXT NOT NULL, created_at, attempts INTEGER NOT NULL DEFAULT 0, next_at, sent_at, last_error)` |
| `1004_commands_seen.sql` | `commands_seen(id TEXT PRIMARY KEY, received_at, finished_at, status)`, so commands are idempotent |
| `1005_ui_state.sql` | `sessions_ui(session_id PRIMARY KEY REFERENCES sessions, photo_deadline_at, cut INTEGER)`, replacing `localStorage` |

- **Rules** (enforced in review and by a CI schema test):
  - (1) Additive only: `CREATE TABLE/INDEX IF NOT EXISTS`, `ADD COLUMN` that is nullable or has a default.
  - (2) No `DROP`, `RENAME`, table rebuilds or CHECK changes.
  - (3) **No new values in existing enum-like columns.** For example, `photos.source` stays `hotfolder|webcam`; EDSDK files arrive through the hot folder and are `hotfolder`. A new meaning gets a new column.
  - (4) Every migration must keep the *previous* App release, and the Go agent until cutover, working.
- **Pre-migration backup:** before applying any pending migration, run `VACUUM INTO 'backups\booth-pre-<name>-<ts>.db'` and keep 3. The DB holds rows, not images, so this is small.
- **Disk budget [A]:** a 200D JPEG L is ~7 MB × 15 takes × 50 sessions/day ≈ 5 GB/day, so ~35 GB at 7-day retention.
  - Recommend camera quality **M** (≈ 3984×2656, still far above 1800×2400 for 6×8).
  - SSD ≥ 256 GB. The doctor alerts when free space drops under 20 GB.

### 3.6 Configuration split

| Device-local (`%ProgramData%\Bykami\booth\config\device.json`, edited in operator settings, works offline) | Cloud-managed (versioned doc from `GET /v1/booth/config`, cached in `config_snapshots`) |
|---|---|
| Device bindings and per-device settings: camera match, relay COM port and pulse ms, printer queue names, strip mode, webcam id | Outlet (id, code, name, address, timezone), booth name/placement |
| Hot-folder path, data root, display rotation/scale, volume | Opening hours and closed dates, open/closed override |
| API base URL; local technician PIN (bootstrap before enrollment) | Catalog: packages (price, duration, take limit, templates, print copies), reprint price |
| Log level; simulator flags (refused in production unless the cloud allows sim) | Features: digital delivery, clips, staff unlock, payment mode `live\|test\|sim` |
| | Consent version and retention days; texts (attract, gallery footer) |
| | Desired device drivers per role (admin picking); staff/technician PIN hashes |
| | Update window, heartbeat interval |

- **Precedence for hardware:** local technician override > cloud desired > automatic (exactly one candidate discovered) > none (role `Missing`). This mirrors framesync's "local wins" (`agent/README.md`). The console shows when a local override is active.
- **Business settings are cloud-only.** If the cloud is unreachable, the last applied snapshot is used, never built-in defaults; prices must never silently revert.
- **Hot reload:** a new config version is fetched on the heartbeat signal (or every 5 min), validated, stored, and **applied only when idle**. Prices take effect at the next session start. A live session keeps its package snapshot, as Go already stores per session.

---

## 4. Solution layout (in-repo `booth/`)

```
booth/
  Bykami.Booth.slnx                 # .NET 10 XML solution format
  global.json                       # sdk 10.0.100, rollForward latestFeature
  Directory.Build.props             # Nullable, TreatWarningsAsErrors, Deterministic, EnableWindowsTargeting (non-Windows)
  Directory.Packages.props          # central package versions (table below)
  version.txt                       # MAJOR.MINOR; CI appends run number → 1.4.<run>
  src/
    Bykami.Booth.Core/              net10.0          domain (sessions, payments, takes, allowance, ledger, retention),
                                                     storage (Microsoft.Data.Sqlite, embedded *.sql), HAL interfaces,
                                                     cloud client + outbox, config model, update planner (pure logic),
                                                     manifest verification (ECDSA P-256)
    Bykami.Booth.Imaging/           net10.0          SkiaSharp compose/filters/derive, templates (embedded builtins), GIF port
    Bykami.Booth.Devices.Sim/       net10.0          sim-camera, sim-printer, sim-trigger, sim-payment
    Bykami.Booth.Devices.Windows/   net10.0-windows10.0.19041.0
                                                     spooler printer (CsWin32 P/Invoke), webcam-mf (MediaCapture),
                                                     relay (System.IO.Ports), http trigger, hotfolder camera,
                                                     discovery (SetupAPI/EnumPrinters), doctor probes, plugin loader
    Bykami.Booth.App/               net10.0-windows  WPF, MVVM, composition root, pipe client, operator UI, Tokens.xaml
    Bykami.Booth.Supervisor/        net10.0-windows  Windows service (UseWindowsService), pipe server, updater, watchdog
    Bykami.Booth.Launcher/          net10.0 (PublishAot, win-x64)  stable stub; no dependencies
  tests/
    Bykami.Booth.Core.Tests/        net10.0   ← runs on macOS/ubuntu/windows (ported Go invariant tests)
    Bykami.Booth.Imaging.Tests/     net10.0   ← golden images generated from Go
    Bykami.Booth.Contract.Tests/    net10.0   ← booth client vs a real API binary (CI job)
    Bykami.Booth.Devices.Tests/     net10.0-windows ← shared device contract suites (sim always; HIL by env)
    Bykami.Booth.App.UiTests/       net10.0-windows ← FlaUI smoke on simulators
  tools/
    Bykami.Booth.Sign/              net10.0   ← CI-only manifest signer (ECDSA P-256, P1363)
  installer/
    install-booth.ps1  switch-to-native.ps1  switch-to-go.ps1
    assigned-access.xml.tmpl  printers\*.dat (DEVMODE captured on bench)  RUNBOOK.md
(private repo bykami-vendor) src/Bykami.Booth.Devices.Canon  (+ EDSDK binaries, vendor-pack workflow)
```

- **Why so few projects:** most logic (Core, Imaging, Sim) is `net10.0`, so **most tests run on the owner's Mac and on ubuntu CI**. Only drivers, UI and the service need Windows.
- Adding .NET does not touch `go.work`, `go test ./...` or pnpm. `AGENTS.md` and `README.md` gain a third product section in Phase 1.

**Packages** (pin exact versions in `Directory.Packages.props` at implementation time):

| Package | Version seen | Licence | Use | Status |
|---|---|---|---|---|
| .NET SDK/runtime | 10.0.x (LTS) | MIT | all | [V] [S1]; windows-2025 image ships 10.0.1xx/2xx SDKs [S33] |
| Microsoft.Data.Sqlite | 10.0.x (10.0.3 depends on SQLitePCLRaw.bundle_e_sqlite3 ≥ 2.1.11; 2.1.12 exists) | MIT | storage | [V] [S32] |
| SkiaSharp + SkiaSharp.NativeAssets.Win32 | 3.119.4 | MIT | imaging | [V] [S29] |
| QRCoder | 1.8.x | MIT | QRIS QR | [V] [S36] |
| CommunityToolkit.Mvvm | latest 8.x | MIT | MVVM | [A] |
| Microsoft.Extensions.Hosting(.WindowsServices) | 10.0.x | MIT | host/service | [A] ships with .NET 10 |
| System.IO.Ports | 10.0.x | MIT | relay | [A] |
| System.Security.Cryptography.ProtectedData | 10.0.x | MIT | DPAPI | [A] |
| Microsoft.Windows.CsWin32 | latest (build-time) | MIT | generated P/Invoke for gdi32/winspool/SetupAPI/WTS | [A] |
| Serilog + .Extensions.Hosting + .Sinks.File | 4.x | Apache-2.0 | rolling logs (14 days) | [A] |
| xunit.v3, FlaUI.UIA3 | latest | Apache-2.0 / MIT | tests | [A] |

- **Deliberately absent:**
  - Any Ed25519 library. .NET 10 added ML-KEM/ML-DSA/SLH-DSA but no Ed25519 type ([S28] [V], inferred), so ECDSA P-256 is used instead.
  - ImageSharp, Magick.NET, Velopack, MSIX tooling, Polly (backoff is ~30 lines).

---

## 5. Hardware abstraction (HAL)

### 5.1 Interfaces (in `Bykami.Booth.Core.Devices`)

```csharp
public enum DeviceRole { Camera, Trigger, Printer, PaymentTerminal, Scanner }   // last two: extension points only
public enum HealthState { Ok, Degraded, Faulted, Missing, Disabled }
public sealed record DeviceHealth(HealthState State, string? Code, string? Detail, DateTimeOffset Since);
public sealed record DeviceDescriptor(DeviceRole Role, string DriverId, string Model, string? Serial,
                                      string? Port, IReadOnlyDictionary<string,string> Facts); // firmware, driver ver…

public interface IDevice : IAsyncDisposable {
    DeviceDescriptor Descriptor { get; }
    DeviceHealth Health { get; }
    event Action<DeviceHealth>? HealthChanged;
    Task<DeviceHealth> ProbeAsync(CancellationToken ct);              // cheap, idempotent, safe when idle
}

public sealed record CameraCapabilities(bool LiveView, (int W,int H)? LiveViewSize, bool RemoteTrigger,
                                        bool NeedsExternalTrigger, bool Motion);
public interface ICamera : IDevice {
    CameraCapabilities Capabilities { get; }
    IAsyncEnumerable<LiveFrame> LiveViewAsync(CancellationToken ct);  // NotSupportedException if !LiveView
    Task<CaptureOutcome> CaptureAsync(CaptureRequest req, CancellationToken ct);
    // Accepted(expectedFileName, source)  — file will appear in hot\ ; ingest stays the single path
    // Refused(reason) | Failed(code, detail)
}
public interface IShutterTrigger : IDevice { Task FireAsync(CancellationToken ct); }

public enum StripMode { DriverPairs2x6, App4x6TwoUp }
public sealed record PrinterCapabilities(IReadOnlySet<Layout> Layouts, bool Cut, StripMode Strip, int Dpi,
                                         IReadOnlyDictionary<Layout,TimeSpan> PerSheet,
                                         bool ReportsJobState, bool ReportsMedia);
public interface IPrinter : IDevice {
    PrinterCapabilities Capabilities { get; }
    Task<SpoolTicket> SubmitAsync(PrintRequest req, CancellationToken ct);   // ticket = queue + spool job id
    Task<PrintProgress> PollAsync(SpoolTicket t, CancellationToken ct);      // Queued|Printing|Stalled(why)|Done|Failed(why)|Gone
    Task CancelAsync(SpoolTicket t, CancellationToken ct);
    Task<MediaReading?> ReadMediaAsync(CancellationToken ct);                // null = unknowable (spooler)
}

public interface IPaymentProvider {            // not a device, same binding mechanism
    string Id { get; }                         // "qris-cloud" | "staff-unlock" | "sim"
    Task<Charge> CreateAsync(ChargeRequest r, CancellationToken ct);
    Task<ChargeState> StatusAsync(string paymentId, CancellationToken ct);
    Task CancelAsync(string paymentId, CancellationToken ct);
}

public interface IDeviceDriver {
    string Id { get; }  DeviceRole Role { get; }  int HalVersion { get; }
    IAsyncEnumerable<Discovered> DiscoverAsync(CancellationToken ct);   // what is plugged in that I could bind
    ValueTask<IDevice> OpenAsync(Binding b, CancellationToken ct);
}
public sealed record Binding(DeviceRole Role, string DriverId, DeviceMatch Match, JsonObject Settings);
public sealed record DeviceMatch(string? Model, string? Serial, string? Port, string? Queue);
```

### 5.2 Capability descriptors
- **Static per driver:** layouts, cut, trigger kind.
- **Dynamic per device:** EDSDK reads the product name, body serial and firmware, then looks up a small built-in table. Example: `"Canon EOS 200D": LiveView 960×640, RemoteTrigger yes` ([S10]).
- **Printers:** matched by driver name from `EnumPrinters` to a built-in spec table. The DS-RX1HS entries come from `printer.go:64-66`: 4R 1200×1800 12.4 s; strip 600×1800 12.4 s ×2 per sheet; 6×8 1800×2400 22 s, sheet cost 2; roll 700; low-media warning at 50.

### 5.3 Registry, discovery, bindings
- Drivers register at startup. Built-in drivers are in-process; vendor packs are loaded as plugins with `HalVersion` checked.
- **Discovery** runs at startup, on USB arrival (`WM_DEVICECHANGE`, debounced 2 s) and on demand. It yields an **inventory**:
  - EDSDK cameras via the camera list.
  - Webcams via `MediaFrameSourceGroup.FindAllAsync`.
  - Print queues via `EnumPrinters` (queue, driver, port).
  - Serial ports via SetupAPI, with VID/PID (CH340 `1A86:7523` labelled "USB relay?").
- **Resolution** per role follows the precedence in §3.6. Required roles: camera and printer. Optional: trigger.
- The inventory is reported in the heartbeat only when its hash changes. The console uses it to offer valid driver choices per role, which is the "admin picks drivers" requirement.

### 5.4 Implementations

| Driver | Role | Notes |
|---|---|---|
| `canon-edsdk` (private) | Camera | **One STA thread** that calls `EdsInitializeSDK` and runs a message pump; every EDSDK call is marshalled onto it. Events are not delivered without a pump on the initialising thread ([S9] [A-community]). Keep strong references to callback delegates, or the GC collects them and the process crashes. **Save-to-host:** `kEdsPropID_SaveTo=Host` + `EdsSetCapacity`; on `DirItemRequestTransfer`, `EdsDownload` to `hot\canon-<nano>.jpg.part` → `EdsDownloadComplete` → rename → nudge ingest. **Live view:** `Evf_OutputDevice=PC`, `EdsDownloadEvfImage` loop ≤ 30 fps, decoded off the UI thread into a `WriteableBitmap`. **Reconnect:** on `kEdsStateEvent_Shutdown` or an error, release and rediscover every 2 s. **Keep-alive:** `ExtendShutDownTimer` every 60 s. Trigger: `TakePicture`/`PressShutterButton`. Only one app can hold the camera session, so the doctor flags EOS Utility or EOS Webcam Utility running ([S6] FAQ unreachable, [A]). |
| `hotfolder` | Camera | Paired with a trigger. `CaptureAsync` fires the trigger and returns `Accepted`; the file arrives via the existing ingest. Timeout 15 s (`CAMERA_TIMEOUT_MS`). |
| `webcam-mf` | Camera | `MediaCapture` + `MediaFrameReader` for preview (mirrored on screen only) and a full-resolution photo for capture → JPEG q92 → `hot\webcam-<nano>.jpg` → ingest records `source='webcam'` from the prefix. Motion clips: 5 s @ 20 fps, 720 long edge (current `Capture.tsx` constants). Needs camera privacy set to "Allow desktop apps" (installer sets it, [A]). |
| `relay-lcus` | Trigger | CH340 serial at 9600 baud: ON `A0 01 01 A2`, OFF `A0 01 00 A1`; checksum = low byte of the sum ([S12] [A-vendor]). Wiring: tip = shutter, ring = focus, sleeve = ground (`design/kiosk.md:167` [V-doc]); one community source has pin 1 shutter, pin 2 focus ([S11]), so **continuity-test the plug**. Default pulse: close focus+shutter together for 300 ms (manual focus) or 800 ms (AF). With a 2-channel board: focus 400 ms, then shutter 150 ms. **[HIL] timing.** The RS-60E3 is listed for the 200D on Canon stores ([S11] [V]). |
| `http-trigger` | Trigger | Port of `agent/internal/shutter`: GET, 15 s timeout, body must be empty or `OK`. |
| `spooler` | Printer | D7. Media is `null` (unknown); the ledger rules. |
| `dnp-sdk` (future) | Printer | Only if DNP supplies an SDK: media counter plus richer status. |
| `qris-cloud`, `staff-unlock`, `sim` | Payment | D8. |
| `sim-camera`, `sim-printer`, `sim-trigger` | all | §5.6 |

### 5.5 Failure modes

| Failure | Detection | Behaviour |
|---|---|---|
| Camera unplugged or powered off mid-session | EDSDK shutdown event or probe | Health `Missing`; capture shows "Kamera terputus. Panggil petugas." Photo timer: keep today's "stop on failure", or pause (**OPEN Q22**). Reconnect loop. |
| Camera busy / AF failure | EDSDK error codes | Retry 3× over 1.5 s. AF failure → recommend manual focus at a fixed distance. The doctor reports it. |
| No card / card full | capture refused | Camera checklist: "Release shutter w/o card: Enable", save to host ([A] 200D menu). |
| Camera running on battery | battery property | Doctor `Degraded` unless on the AC coupler (ACK-E18 kit [A]). |
| WinUSB (Zadig) bound | SetupAPI service name | Doctor `Faulted` with revert steps. |
| Printer queue missing | `OpenPrinter` fails | Printer `Faulted`, booth won't sell (Go made this fatal at startup; native keeps the UI up and says why). |
| Paper/ribbon out, door open, offline | `GetJob`/`GetPrinter` status bits, **[HIL]** whether the DNP driver reports them | Wait through stalls within the budget; staff alert on the operator screen. After the budget: cancel and fail, so nothing is consumed and the allowance returns. |
| App crashed during printing | `print_jobs.state='printing'` at startup | Reattach by `spool_job_id`; if the job is gone, compare with `JOB_STATUS_PRINTED` knowledge **[HIL]**, else fail with reason `interrupted`. |
| Relay COM port gone | `SerialPort` open/write fails | Trigger `Missing`; hot-folder capture refuses with a reason. |
| Webcam in use or privacy-blocked | `MediaCapture` init fails | `Faulted` with the privacy hint. |
| Tether app not running (hot folder) | no file in 15 s | Capture `Failed(no_file)`. |

### 5.6 Simulators
- `sim-camera`: synthetic test card plus timestamp plus session id, or rotating sample photos. Settings: latency, failure rate, disconnect-after-N.
- `sim-printer`: writes the composed page to `sim-prints\`. Settings: speed factor, paper-out after N sheets, stall durations.
- `sim-payment`: auto-settle after N seconds, or a button on the operator screen.
- Simulators bind like any driver. In production builds they are refused unless the cloud config says `payments: sim`, and the yellow "MODE UJI COBA — pembayaran disimulasikan…" banner always shows when any sim is bound (copy from `App.tsx`).

### 5.7 Health, doctor, diagnostics
- Every device exposes `Health`. The aggregate goes into the pipe `status` → Supervisor heartbeat → console.
- **Doctor** (operator screen and remote `doctor` command) ports `bykami-agent doctor` minus gphoto2. Checks:
  - Edition/build, timezone vs outlet, clock skew vs server.
  - Disk, power plan and USB selective suspend, Smart App Control state.
  - Camera: driver binding, EOS Utility running, battery/AC, image quality, colour space (warn on AdobeRGB).
  - Printer: queues exist; page size per queue vs layout; strip mode.
  - Relay port, network reachability, credential present.
- **Crash dumps** with zero code: WER `LocalDumps` registry key for `Bykami.Booth.App.exe` and the Supervisor into `logs\dumps\` (mini, keep 5). This also captures native EDSDK crashes.
- **Diagnostics bundle** (remote command): logs, doctor JSON, `PRAGMA integrity_check`, config snapshot, inventory, dumps. **Never photos, phone numbers or tokens.** Phones are masked in logs.

### 5.8 Test approach
- **Contract suites per role:** abstract xUnit classes such as `CameraContract<TFactory>` and `PrinterContract<TFactory>`. Sims run them in CI. Real drivers run the same suites on the bench when `BYKAMI_HIL=camera,printer,relay` is set.
- **Fault injection:** through the sim settings.
- **HIL acceptance numbers:** see Phase 5 in §10.

---

## 6. Native UI: screens, tokens, motion

- **Screens:** port 1:1 from `apps/kiosk/src/screens/*` with the same Indonesian copy, and keep the constants:
  - Countdowns 5 s / 3 s, hold 1.4 s, flash 320 ms, Pay poll 2 s, Done reset 12 s.
  - Attract: "Sentuh untuk mulai", "Rp 45rb sekali sesi" (the price comes from config).
  - Consent strings from `Delivery.tsx`; `ConsentVersion` stays `kiosk-consent-2026-07` until the text changes.
- **New screens:**
  - `closed`: hours from config.
  - `maintenance`: "Sebentar, booth sedang diperbarui…" or a device fault.
  - `operator`: PIN pad, Status, Devices, Media, Prints, Network, Enrollment, Doctor, Exit.
- **Walk-away timeout:** `design/kiosk.md` specifies 45 s. **It is not implemented today** (grep [V]). Recommend implementing it on pre-payment screens only (**OPEN Q23**).

**Token mapping** (`apps/kiosk/src/styles.css` → `App/Themes/Tokens.xaml`):

| CSS | XAML resource | Type | Notes |
|---|---|---|---|
| `--ink #1a1a1a`, `--cream #f6efe3`, `--red #be3a31`, `--green #1e7a55`, `--pink #f3c9c3`, `--yellow #e7b23f`, `--surface #fffcf7`, `--muted #6b6257`, `--accent-2 #dcebe1` | `Ink`, `Cream`, … + `InkBrush`, `CreamBrush`, … | `Color` + frozen `SolidColorBrush` | Window background `CreamBrush`; text `InkBrush` |
| `--stroke 2px`, `--stroke-thick 3px` | `Stroke`, `StrokeThick` | `Thickness` | `BorderThickness` |
| radii xs 8 / sm 12 / md 16 / lg 24 / xl 32 / btn 20 / img 18 | `RadiusXs`…`RadiusImg` | `CornerRadius` | Images clipped with a rounded `RectangleGeometry` |
| spacing `--s-1..--s-8` = 4/8/12/16/24/32/48/64 | `S1..S8` (`sys:Double`), `PadS1..PadS8` | `Double`/`Thickness` | |
| `--tap 64px` | `Tap` | `Double` | `MinHeight`/`MinWidth` in every tappable style |
| `--shadow 4px 4px 0 ink`, `--shadow-lg 6px 6px 0` | `ShadowOffset` (4), `ShadowOffsetLg` (6) | `Double` | A **template part**: an ink `Border` behind the face, offset by `TranslateTransform`. Not `DropShadowEffect`, which is a blurred pixel shader. |
| `--ease cubic-bezier(0.22,1,0.36,1)` | `EaseOut` | `KeySpline` `"0.22,1 0.36,1"` | `SplineDoubleKeyFrame`, same semantics as CSS |
| Display 40/700, Heading 28/600, Body 18, Caption 14 | `TextDisplay`, `TextHeading`, `TextBody`, `TextCaption` | `Style` | Letter-spacing dropped (D2) |
| Fonts: Pretendard → Plus Jakarta Sans → Manrope → Inter (local only) | `UiFont` = `./Fonts/#Pretendard, ./Fonts/#Plus Jakarta Sans` | `FontFamily` | Embed as resources (all SIL OFL [A], check each licence file); `.hand` → `Segoe Script` (system font) |
| `.btn` red/cream/2px ink/radius 20/shadow; `:active` translate(4,4) + no shadow; disabled flat | `ButtonPrimary`, `ButtonSecondary`, `ButtonGhost`, `ButtonBig` (22 px, `MinHeight` 76) | `ControlTemplate` | `IsPressed` → face `TranslateTransform 4,4`, shadow collapsed; `IsEnabled=False` → `SurfaceBrush`/`MutedBrush`, no shadow |
| `rise` 200 ms fade + 8 px | `Storyboard x:Key="Rise"` | | Opacity 0→1, Y 8→0, `EaseOut` |
| `prefers-reduced-motion` | `Motion.Enabled = SystemParameters.ClientAreaAnimation` | | Skip storyboards when off [A] |
| No gradients, no blurred shadows | Lint in review | | |

- **Touch:**
  - Hide the cursor. `Stylus.IsPressAndHoldEnabled=False`, `ScrollViewer.PanningMode=VerticalOnly`, and handle `ManipulationBoundaryFeedback` so the window doesn't bounce.
  - The WM_POINTER stack (`Switch.System.Windows.Input.Stylus.EnablePointerSupport`) stays **off by default**; evaluate it on the bench.
  - Use an on-screen numeric keypad for phone numbers and PINs, never the Windows touch keyboard.
- **Rendering budget:** live view ≤ 30 fps into a reused `WriteableBitmap`; decode off the UI thread; freeze bitmaps; transitions animate opacity/transform only. **[HIL]** check frame pacing on the booth PC.
- **Display orientation and resolution are unknown** (**OPEN Q16**). Layouts are designed in device-independent pixels at 100% scaling.

---

## 7. API contract

### 7.1 Principles
- **Host and prefix:** `https://app.bykami.id/v1/booth/...`. New endpoints are additive, so they don't break `/v1`. Breaking changes would go to `/v2` (`design/kiosk.md`).
- **Headers on every booth request:**
  - `Authorization: Bearer <token>`
  - `Bykami-Booth-Version: 1.4.27`
  - `Bykami-Booth-Component: app|supervisor`
  - `User-Agent: bykami-booth/1.4.27`
  - `Idempotency-Key: <id>` on creating POSTs
- **Errors:** the existing envelope `{"error": "<message>"}` (`httpapi.go:474`), plus a machine-readable `"code"` field. The code field is additive and old clients ignore it.
- **Compat floor:** booths below `min_version` get `426 {"code":"upgrade_required"}` on data endpoints. Heartbeat, vendor and release endpoints always answer, so a booth can always update itself out of trouble.
- **Cadences:**

| Call | Cadence |
|---|---|
| heartbeat | 30 s ± 5 s jitter; after 10 consecutive failures, 120 s |
| config | on version change, or every 5 min with `If-None-Match` |
| frames | 5 min (existing), plus on a config change |
| payment status | 2 s while the QR is visible |
| outbox | full-jitter exponential backoff, base 1 s, cap 5 min |
| uploads | background, when idle |

- **Idempotency:**
  - Payments by `(booth_id, payment_id)`.
  - Events by `id` (16 random bytes hex).
  - Command acks by command id; the booth records executed ids in `commands_seen`.
  - Uploads by SHA-256.
- **Clock:** every response carries `server_time`. The booth logs skew over 2 min (a doctor warning). TTL countdowns use a monotonic clock (`Stopwatch`), so wall-clock jumps don't affect them.

### 7.2 Endpoints

| Method & path | Caller | Purpose |
|---|---|---|
| `POST /v1/booth/enroll` (no auth; code) | Supervisor | `{code, machine:{name, windows_build, fingerprint}}` → `{booth_id, token, outlet}`. Single use; 410 when used or expired. |
| `POST /v1/booth/heartbeat` | Supervisor | State up; desired state and commands down (§7.3). |
| `GET /v1/booth/config` (ETag = version) | App | Resolved config doc; `304` when unchanged. |
| `GET /v1/booth/frames`, `GET /v1/booth/frames/{id}` | App | **Unchanged.** Now also accept per-booth tokens. |
| `POST /v1/booth/templates`, `PUT /v1/booth/templates/art/{sha256}` | App | **Unchanged.** With a per-booth token, the outlet comes from the booth record and a mismatching body `outlet` gets 409. |
| `POST /v1/booth/payments` | App | `{payment_id, session_id, kind: session\|reprint, package_id?, amount_idr}` → `{payment_id, qr_string, expires_in, provider_ref}`. 409 `price_changed` (with `config_version`) if the amount ≠ the current price; 502 `provider_unavailable`. |
| `GET /v1/booth/payments/{id}` | App | `{state: pending\|settled\|expired\|failed\|cancelled, settled_at?}`. If no webhook arrived after 10 s, the API checks Xendit itself (rate-limited) [A endpoint]. |
| `POST /v1/booth/payments/{id}/cancel` | App | Best effort on booth expiry or cancel. Later webhooks are flagged `late`. |
| `POST /v1/booth/events` | App | `{events:[{id, kind, at, session_id?, data}]}` → `{accepted:[…], duplicates:[…]}`. No PII. |
| `POST /v1/booth/diagnostics` | Supervisor | Multipart bundle ≤ 10 MB, tied to a command id. |
| `GET /v1/booth/vendor/{name}/{version}` | Supervisor | Signed vendor pack (D13). |
| `GET /v1/booth/releases/stable` (public, cacheable) | installer | `{version, manifest_b64, signature_b64, urls[]}`, so the first install needs no GitHub API call. |
| `POST /v1/booth/uploads` → presigned PUT → `POST …/{id}/complete` | App | **Only if** digital delivery is chosen (**OPEN Q8**). The agent never holds storage credentials (`design/infrastructure.md` [V]). |
| `POST /v1/payments/xendit/callback` (public) | Xendit | Verify `x-callback-token` in constant time; idempotent by `external_id`. |

**Event kinds:** `session.started|paid|abandoned|closed`, `payment.created|settled|expired` (as the booth saw them), `print.done|failed` (layout, copies, sheets, reason), `media.loaded|adjusted`, `device.health` (role, from, to, code), `app.started`, `config.applied`, `update.*`, `error` (code).

### 7.3 Heartbeat payloads

```jsonc
// POST /v1/booth/heartbeat  (Supervisor; app fields come from the pipe "status")
{
  "booth_time": "2027-01-10T08:00:00Z", "uptime_s": 86400,
  "versions": {"app": "1.4.27", "supervisor": "1.4.27", "launcher": "1.0.3", "vendor": {"canon-edsdk": "13.21.10"},
               "windows": "10.0.26100.xxxx"},
  "app": {"state": "idle", "session_id": null, "live_since": null, "last_status_at": "…"},  // "down" if no pipe
  "update": {"state": "idle", "target": null, "error": null},
  "config": {"applied_version": 42, "pending_version": null},
  "devices": [{"role": "camera", "driver": "canon-edsdk", "model": "Canon EOS 200D", "health": "ok", "code": null},
              {"role": "printer", "driver": "spooler", "model": "DS-RX1", "health": "degraded", "code": "paper_low"}],
  "media": {"sheets_remaining": 312, "low": false},
  "queues": {"outbox": 0, "uploads": 3, "print": 0}, "disk_free_gb": 120,
  "inventory_hash": "sha256:…", "inventory": null,          // full list only when the hash changed
  "acks": [{"id": "cmd_…", "status": "done", "detail": ""}]
}
// 200 response
{
  "server_time": "…", "heartbeat_interval_s": 30, "min_version": "1.3.0",
  "booth": {"id": "bth_…", "name": "Jajag #1", "outlet": {"id": "…", "code": "jajag", "timezone": "Asia/Jakarta"}},
  "config_version": 43,
  "release": {"version": "1.4.28", "manifest_b64": "…", "signature_b64": "…",
              "urls": ["https://github.com/<owner>/bykami/releases/download/booth-v1.4.28/bykami-booth-1.4.28-win-x64.zip"],
              "urgent": false} ,                              // or null
  "vendor": [{"name": "canon-edsdk", "version": "13.21.10", "sha256": "…"}],
  "commands": [{"id": "cmd_…", "kind": "restart_app", "args": {}, "expires_at": "…"}]
}
```

- **Commands are imperative one-shots** with an expiry: `reload_config`, `resync_frames`, `clear_cache` (frames cache and derivatives only; never originals or sheets inside retention), `doctor`, `collect_diagnostics`, `restart_app`, `reboot`.
- `restart_app` and `reboot` wait for idle, unless the command carries `force` (manager only).
- **Desired state is declarative:** config version and release version. It is not a command, so repeated delivery is harmless.

### 7.4 Offline behaviour

| Situation | Booth behaviour |
|---|---|
| WAN down at idle | Attract says QRIS is unavailable ("Pembayaran QRIS sedang tidak tersedia. Silakan bayar di kasir."). If `staff_unlock` is enabled, staff can open a paid session with PIN plus reason (event queued). Otherwise no sale. |
| WAN drops while the QR is shown | Keep polling until local expiry → abandon (existing semantics). If the customer shows a paid receipt, staff unlock with reason `paid_unconfirmed`; the API reconciles it against the late webhook. |
| WAN down after payment | **No effect:** shoot, print, done. Events and uploads queue in the outbox. |
| API down, Xendit up | Same as WAN down. The booth never talks to Xendit. |
| GitHub down | Updates are delayed; nothing else. |
| Cloud unreachable for days | Keeps selling with the last config snapshot (staff unlock only, if enabled). Frames from cache. Heartbeat backs off. Purge keeps running. |

### 7.5 `api/` changes (Go; deployed only via `gh workflow run api.yml`)
- **Migrations:**
  - `0016_booths.sql`: `booths(id, name, outlet_id → attendance_outlets, placement, created_at, revoked_at)`, `booth_tokens(hash UNIQUE, booth_id, created_at, revoked_at, last_used_at)`, `booth_enrollments(code_hash, booth_id, expires_at, used_at, created_by)`.
  - `0017_booth_control.sql`: `booth_status` (latest heartbeat JSON plus `last_seen_supervisor`/`last_seen_app`, upserted), `booth_status_log` (state changes only), `booth_commands(id, booth_id, kind, args, created_by, created_at, expires_at, delivered_at, acked_at, status, detail)`, `booth_configs(id, scope: global|outlet|booth, scope_id, version, body, published_by, published_at)`.
  - `0018_booth_releases.sql`: `booth_releases(version PK, tag, manifest, signature, min_secure_version, verified_at, notes)`, `booth_release_channels(channel PK, version)`, `booths.release_pin`, `booths.channel`, `booth_vendor_packs(name, version, sha256, manifest, signature, blob, uploaded_by, uploaded_at)`.
  - `0019_booth_payments_events.sql`: `booth_payments(payment_id, booth_id, session_id, kind, amount_idr, provider, provider_ref, state, created_at, expires_at, settled_at, late INTEGER, refund_state)`, `booth_events(id PK, booth_id, kind, at, received_at, session_id, data)`. Event retention per **OPEN Q19**.
- **Packages:** `internal/booths` (enrollment, tokens, heartbeat processing, commands, config resolution, desired release), `internal/boothpay` (Xendit QR client, webhook, state machine, late/refund flags), `internal/releases` (GitHub poller every 10 min plus manual refresh, ECDSA P-256 manifest verification, `BOOTH_RELEASE_PUBKEY` env).
- **Middleware:** `booth()` accepts the shared secret (legacy, frames/templates routes only) **or** a per-booth token (all booth routes). It records `last_seen_app` or `last_seen_supervisor` from `Bykami-Booth-Component`. A missing version header is logged as "legacy agent".
- **Secrets:** Xendit secret key and callback token (Ansible-managed env, like the other secrets). No GitHub token is needed unless rate-limited. A read-only token is needed only if vendor packs are pulled from a private repo instead of uploaded.
- **Console pages** (`api/internal/admin`, Go templates):

| Route | Role |
|---|---|
| `GET /booths` (list: online if heartbeat < 90 s, app state, version, update state, device health, media, attention badges) | staff |
| `GET /booths/{id}` (inventory, bindings, local overrides, command history, diagnostics downloads) | staff |
| `POST /booths` (create: name, outlet) | manager |
| `POST /booths/{id}/enroll` → code shown once | **manager + re-auth** (operators pattern) |
| `POST /booths/{id}/revoke` | **manager + re-auth** |
| `POST /booths/{id}/outlet`, `/devices` (desired driver per role) | manager |
| `POST /booths/{id}/commands` (`reload_config`, `resync_frames`, `doctor`, `collect_diagnostics`, `restart_app`) | staff |
| `POST /booths/{id}/commands` (`reboot`, `clear_cache`, any `force`) | manager |
| `POST /booths/{id}/release` (pin version / channel) | manager |
| `GET/POST /booth-settings/{outlet}` (hours, texts, features; **prices**) → publish new config version | staff for texts/hours; **manager + re-auth for prices** |
| `GET /booth-releases`, `POST /booth-releases/refresh`, `POST /booth-releases/{v}/channel` | manager |
| `POST /booth-vendor` (upload signed vendor pack) | manager + re-auth |
| `GET /booth-payments?late=1`, `POST /booth-payments/{id}/refunded` | staff view; manager marks refunded |

### 7.6 Keeping the Go agent working
- Until cutover, `BYKAMI_BOOTH_TOKEN` stays set on the API, so the Go agent's frames sync and reports keep working unchanged. New endpoints never accept the shared token.
- **Cutover:** unset the variable. The shared-token path already answers 503 when unset (`booth.go`), and the Go agent keeps its cached frames.
- **Honest limitation:** the Go agent has **no live payment provider**, so it is not a fallback for selling with QRIS. After the pilot starts, the rollback target is the *previous native version* (§8.7). Rolling back to Go is a last resort that only sells with cashier payment.

---

## 8. OTA end to end

### 8.1 Options evaluated

| Option | Fit | Verdict |
|---|---|---|
| **Own updater (versions dir + Launcher + Supervisor)** | Session-aware deferral, service update, signed manifest with version floor, self-test, probation, rollback, crash-loop guard. All under our control. ~1.5–2k lines including tests. | **Chosen** |
| MSIX + App Installer | Mandatory signing (self-signed cert must be trusted on each booth). Packaged services exist since Windows 10 2004, but community statements conflict on LocalSystem services and auto-update of service packages ([S22]). Downgrade/rollback guidance is limited. Packaged desktop apps aren't the documented single-app kiosk path [A]. | Rejected |
| Velopack | `Setup.exe` installs per-user into `%LocalAppData%`; per-machine needs the MSI. The updater replaces `current` and "will attempt to automatically kill any processes running inside `current`". Services aren't covered; signing is only "recommended"; no publisher-signature check of feeds is documented ([S23] [V]). We'd still build deferral, service handling, verification and rollback ourselves. | Rejected (but we copy its stable-stub pattern) |
| Go agent's scheme (poll GitHub list, rename running exe) | Unordered list, first page only, 60/h per IP, signature not bound to a version, never run on Windows ([S14] [S15], `update.go` [V]) | Replaced |

### 8.2 Package and manifest
- **Release assets** on tag `booth-v<semver>` (prefix distinct from `agent-*` and `api-*`):
  - `bykami-booth-<v>-win-x64.zip`: `app\`, `supervisor\` (self-contained publishes) and `launcher\Bykami.Booth.Launcher.exe` (AOT).
  - `bykami-booth-<v>.manifest.json`
  - `bykami-booth-<v>.manifest.sig`: base64 of the 64-byte IEEE-P1363 ECDSA P-256 signature.
- **Manifest:**

```json
{"type":"release","product":"bykami-booth","version":"1.4.28","commit":"<sha>","created_at":"…",
 "min_secure_version":"1.4.20","hal_version":1,
 "requires":{"windows_build_min":22621},
 "files":[{"name":"bykami-booth-1.4.28-win-x64.zip","size":71234567,"sha256":"…"}],
 "migrations":["0001_sessions_and_photos.sql","…","1005_ui_state.sql"],
 "launcher_sha256":"…"}
```

- The signed message is `"bykami-booth-manifest-v1\n" + <exact manifest bytes>`. That gives domain separation from the Go agent's scheme and any other use of the key. The booth verifies the bytes it received (`manifest_b64`) and only then parses them.

### 8.3 Keys
- **New release key:** ECDSA P-256.
  - **Why not reuse the ed25519 key:** .NET has no in-box Ed25519 ([S28]), and Windows PowerShell 5.1 can't verify it, which is why `install-booth.ps1` skips signatures today. Keeping the keys separate per product also means a leak of one doesn't compromise the other, and it rules out cross-protocol confusion with the Go agent's digest-only signatures.
  - **Secret:** `BOOTH_RELEASE_KEY` (PKCS#8 PEM) in GitHub environment `release`, which already gates `agent.yml` with required reviewers.
  - **Public key:** compiled into Supervisor and Launcher, embedded in `install-booth.ps1`, and set as API env `BOOTH_RELEASE_PUBKEY`.
- **Vendor key:** separate; it lives in the private repo's environment and can only sign `type: vendor-pack` (D13).
- **Rotation:** a key-id field plus a list of two trusted keys in the Supervisor. Ship a release signed by the old key that trusts both, then switch. A compromised key is bounded by environment approvals and the floor.
- **Verification code** (identical in Supervisor, API and installer):
  - .NET: `ECDsa.Create(ECParameters{Curve=nistP256, Q})` → `VerifyData(msg, sig, SHA256)`. P1363 is the default format.
  - Go: `crypto/ecdsa.Verify` with r and s split from the 64 bytes.
  - PowerShell 5.1 (.NET Framework 4.8): the same `ECDsa.Create(ECParameters)` → `VerifyData`. **[A]** Prove it in Phase 6.
- **Authenticode:** optional (**OPEN Q13**).
  - Integrity comes from the manifest. Downloads via `HttpClient` carry no Mark-of-the-Web, so SmartScreen never sees them.
  - Smart App Control must be **off** on booths with unsigned binaries. It can be toggled without reinstalling on current 24H2/25H2 ([S19] [V]). The doctor checks it.
  - Azure Artifact Signing public trust is unavailable to Indonesian individuals (US/CA only) and organisations (US/CA/EU/UK) ([S17] [V]). Commercial OV certificates are capped at 460 days from 2026-03-01 ([S18] [V]) and need a cloud HSM.

### 8.4 Release workflow `.github/workflows/booth.yml`
- **Rules from `design/infrastructure.md`:** actions pinned to SHA, per-job permissions, never `pull_request_target`, untrusted input via `env`. Triggers: `push`/`pull_request` on `booth/**` and the workflow file, plus `workflow_dispatch`.
- **Jobs:**
  1. `portable` (ubuntu-24.04): `dotnet test` Core/Imaging, plus a compile-only build of the Windows projects (`EnableWindowsTargeting`).
  2. `windows` (**`windows-2025`, pinned rather than `windows-latest`**, since that label moved in mid-2026 [S33]): build Release; all tests, including the FlaUI smoke on simulators.
  3. `contract` (ubuntu): `go build ./api/cmd/bykami`, start it on a temp SQLite with test env, then run `Bykami.Booth.Contract.Tests` against it. This checks the contract without sharing code (AGENTS.md).
  4. `release` (needs 1–3; main only; `environment: release`; `permissions: contents: write`; `windows-2025`):
     - version = `version.txt` + `github.run_number`
     - `dotnet publish` App and Supervisor `-r win-x64 --self-contained -p:PublishReadyToRun=true`
     - Launcher `-p:PublishAot=true` (needs the image's MSVC linker [A])
     - zip (sorted entries) → SHA-256 → manifest → `tools/Bykami.Booth.Sign` with `BOOTH_RELEASE_KEY` from env
     - `gh release create booth-v$V --latest=false` (never hijack the repo's "latest", which is sorted by commit date [S15])
- **Two gates:** environment approval decides that the build is trustworthy; the console decides who receives it. Public repo → standard GitHub-hosted runners are free [A].

### 8.5 Rollout
- **Ingestion:** the API polls GitHub every 10 min (all pages, filter `booth-v*`), downloads manifest and signature, verifies them, and stores them. Unverified releases are invisible.
- **Channels:** `pilot` and `stable`, plus a per-booth pin. Desired version = pin ?? channel. A new verified release lands on nothing until a manager assigns it.
- **Recommended policy (OPEN Q12):**
  - pilot = 1 booth; stable after 72 h clean.
  - Maintenance window 22:30–09:30 outlet time.
  - `urgent` releases skip the window, never a live session.
- **Floors:**
  - `min_secure_version` (in the signed manifest): the booth refuses any lower version, even if the API asks. This protects against a compromised API.
  - `min_version` (API compat floor): the booth treats being below it as urgent; the API answers 426 on data endpoints.

### 8.6 Updater state machine (Supervisor)
- State lives in `%ProgramData%\Bykami\booth\state\update.json`, written atomically:

```json
{"current":"1.4.27","previous":"1.4.26","pending":null,"attempts":0,"bad":["1.4.25"],
 "floor":"1.4.20","stage":"idle","since":"…","last_error":null}
```

1. **Decide.** Desired version D comes from the heartbeat. Skip if D = current, if D is in `bad` (unless the API sends a new desired generation), or if D < floor.
2. **Verify.** Signature with the release key; `product`/`type`/`version` = D; `min_secure_version` ≤ D.
3. **Download.** Into `versions\D.download\` with HTTP Range resume, then size + SHA-256. Extract to `versions\D.staging\` with zip-slip protection, then rename to `versions\D\`.
4. **Self-test, before any swap.** As SYSTEM, run `versions\D\supervisor\Bykami.Booth.Supervisor.exe --self-test` and `versions\D\app\Bykami.Booth.App.exe --self-test`. These load all assemblies, parse embedded migrations, open a *copy* of `booth.db` and migrate it, and must exit 0 within 60 s. Failure → mark bad, report, stop.
5. **Wait for idle.** Proceed only when all of these hold:
   - The App reports `idle` (no session `awaiting_payment`/`open`, no queued or printing job, no capture in flight, attract shown ≥ 30 s).
   - It is inside the window, or the update is `urgent`/below the compat floor.
   - If the App is unresponsive: DB read-only check for a live session; none → proceed. A hung App is a reason to update.
   - **A live session younger than its package duration + 15 min is never interrupted.**
6. **Swap** (each step persisted before the next):
   - a. `update.json`: `pending = D`, `previous = current`, `attempts = 0`, `stage = swapping`.
   - b. Write `state\current-version = D`. The Launcher reads it on its next start.
   - c. If `launcher_sha256` changed: rename the running Launcher exe to `.old`, then copy in the new one (rename-in-use is allowed on Windows).
   - d. Pipe `exit {reason:update}` → App shows maintenance, closes the DB, exits 0 → Launcher exits → Assigned Access restarts the Launcher → it starts `versions\D\app\…`. Kill after 30 s if the App doesn't exit.
   - e. `ChangeServiceConfig(ImagePath = versions\D\supervisor\…)`. Spawn `versions\D\supervisor\… --restart-service`, detached and broken away from the job object. It stops the service, waits, then starts it.
7. **Verify (new Supervisor).**
   - Increment and persist `attempts` first. If `attempts > 3` → rollback.
   - Wait ≤ 120 s for the App `hello` with version D and `status: idle`.
   - **Probation 10 min:** ≥ 2 App restarts or a watchdog kill → rollback.
   - Success → `current = D`, `pending = null`, prune `versions\` to current + previous, report `committed`.
8. **Rollback:**
   - `current-version = previous`; `ImagePath = previous`.
   - App exits (killed if hung) and the previous Supervisor is restarted.
   - Mark D bad and report `rolled_back {reason}`.
9. **Emergency net if the new Supervisor can't run at all:**
   - SCM failure actions: restart after 5 s, restart after 10 s, then **run command** `"…\Bykami.Booth.Launcher.exe" --rollback`. The stable AOT stub sets `ImagePath` and `current-version` back to `previous` and starts the service.
   - Reset period 1 h. `failureflag 1`, so non-crash failures count too.
   - The self-test in step 4 makes this path rare.

### 8.7 Migration safety
- Forward-only and additive (§3.5), so an older App always runs on a newer DB. Rollback never needs a down-migration. Pre-migration backups cover corruption, restored by a technician.
- Old versions stay in `versions\previous` until the next commit, so a rollback needs no download.

### 8.8 First install (`booth/installer/install-booth.ps1`, idempotent, run elevated)
1. **Preflight:** Windows 11 Pro ≥ 22621, x64, TPM, admin; Smart App Control state (offer to turn it off, with the reason); disk.
2. **Fetch** `GET https://app.bykami.id/v1/booth/releases/stable` (or `-Version`). Download zip and manifest; **verify the ECDSA signature and SHA-256 in PowerShell.**
3. **Lay out** `C:\Program Files\Bykami\Booth\versions\<v>\`, the Launcher at the root, and `state\current-version`.
4. **Data root** `%ProgramData%\Bykami\booth\...` (the Go agent's root):
   - ACLs: Users Modify on data dirs; `secrets\` SYSTEM/Admins full, Users read; `state\` Users read.
5. **Service `BykamiBooth`:** auto start, LocalSystem, with the failure actions from §8.6.
6. **Windows hardening (Appendix B):**
   - Power: never sleep; USB selective suspend off.
   - Windows Update: active hours (max 18 h [S35]), "turn off auto-restart during active hours", deadlines.
   - Timezone = outlet; camera privacy; notifications; WER LocalDumps; BitLocker TPM (**OPEN Q27**).
7. **Printers:** check `DS-RX1` and `DS-RX1 cut` exist (the DNP driver is installed first, from DNP). Restore the captured DEVMODE files (`PrintUIEntry /Sr`).
8. **Enrollment:** prompt for the code → `Bykami.Booth.Supervisor.exe --enroll <code>` → credential stored → vendor pack fetched and verified.
9. **Assigned Access:** fill `assigned-access.xml.tmpl` (single app, Launcher path, auto-logon, breakout sequence) and apply it as SYSTEM via a one-shot scheduled task ([S5]).
10. **Go agent present?** Stop and disable `bykami-agent`, remove the Chrome Startup shortcut, keep the binaries (`switch-to-go.ps1` reverses this).
11. **Reboot.** Auto-logon → Launcher → App → doctor → console shows the booth online.

### 8.9 Monitoring
- The console shows per booth: online/offline (heartbeat < 90 s), `last_seen_app` vs `last_seen_supervisor` (which tells "App alive, Supervisor dead" apart from the reverse), app state, version and update state, `rolled_back`/`failed` badges, device health, media, outbox depth, and late payments.
- **Alerts** (WhatsApp/email) wait for the provider decision; it is already an owner blocker (`STATUS.md`). The console badges come first.

---

## 9. Config and location

### 9.1 Model
- **Outlet** = a physical store (`attendance_outlets`, **OPEN Q9**). It carries name, address and IANA `timezone`: WIB is the default, and WITA/WIT are supported for expansion; .NET on Windows resolves IANA ids [A].
- **Booth** = one PC with its own identity, linked to one outlet, plus a free-text `placement` ("lantai 2 dekat kasir").
- **Config resolution, server-side:** global defaults ← outlet settings ← booth overrides → one doc with a monotonically increasing `version`.
- **Gallery footer text:** outlet name, address and handle from outlet fields.
- **"Receipt text":** the meaning is unclear (**OPEN Q20**). Recommend no new code: date and outlet name belong in the frame PNG, which is already templated.
- **Opening hours** are evaluated on the booth, in the outlet's timezone. The doctor warns when Windows' timezone ≠ the outlet's.

### 9.2 Operator settings on the booth
- **Entry:** a 3 s long-press on a hidden corner of the attract or closed screen, or Ctrl+Shift+F12 on a USB keyboard → on-screen PIN pad.
- **Roles** (**OPEN Q11**):
  - **staff:** status; load roll (ledger `load`); adjust media with a reason; test print (logged as an adjustment); retry or cancel a stuck job; staff unlock (if enabled); restart the App; temporary close/open.
  - **technician:** everything staff can do, plus device bindings and settings, enrollment, doctor, network checks, log export, exit to Windows (still behind the Assigned Access breakout plus admin credentials).
- **PINs:**
  - Hashes come from cloud config (PBKDF2-SHA256, ≥ 600k iterations like the API's operator passwords [A]), with lockout after 5 failures for 5 min.
  - Cached hashes work offline. Before enrollment, a local technician PIN is set by the installer.
- **Editable offline:** media, bindings, staff unlock (if the last snapshot allows it), close/open.
- **Never on the booth:** prices, catalog, features, enrollment (needs the cloud).

### 9.3 Versioning and hot reload
- Publishing in the console creates `booth_configs` version N+1. The next heartbeat returns `config_version` N+1. The Supervisor sends `config_available` to the App, which fetches it (`If-None-Match`), validates and stores it, **then applies it when idle**.
- **Applied means:** new attract copy, new prices for the next session, hours re-evaluated, device bindings re-resolved (only roles whose binding changed are re-opened).
- The App reports `applied_version`. The console shows booths still on N.

### 9.4 Onboarding a new booth (runbook target: ≤ 60 min, measured in Phase 7)
1. **Console (manager):** create the booth (name, outlet) → "Generate enrollment code" (re-auth) → 8-character code, valid 60 min.
2. **On site (technician):**
   - Fresh Windows 11 Pro; BIOS "power on after AC loss"; DNP driver; hardware connected; camera menu checklist (Appendix B).
   - Run `install-booth.ps1`, enter the code, reboot.
3. **First boot:** the doctor runs. Single candidates bind automatically; otherwise the technician binds in operator settings, or the admin picks in the console. Load the roll (ledger), run a test print, then a test session with `payments: test` (Xendit test mode) or `sim`.
4. **Console:** booth online, devices OK → set `payments: live`, channel `stable`, open hours.

---

## 10. Phased port plan

The rough sizes assume one experienced C#/WPF developer **[A]**.

| # | Phase | Size | Output | Acceptance evidence |
|---|---|---|---|---|
| 0 | **Decisions & procurement** (owner; runs in parallel) | 1–3 wk calendar | OPEN Q1–Q14 answered in a `refs/` decision record; EDSDK application submitted (needs the entity); booth-spec Windows x64 PC as dev/HIL bench; bench hardware (200D + AC coupler, relay, RX1HS + 1 roll); Xendit test account | Committed decision record; Canon application receipt; photo of the bench |
| 1 | **Skeleton, domain, storage** | 2–3 pw | `booth/` solution; CI jobs `portable` + `windows`; Core with ported invariants and SQLite migrations; ingest; print-queue logic; ledger (Appendix A rows 1–9, 16–19, 22–24) | CI green on ubuntu and windows, plus local `dotnet test` on the Mac. **Schema test:** a `sqlite_master` dump of a .NET-created DB equals a Go-created DB (excluding `1xxx`). A Go smoke test opens the .NET-created fixture. Run URLs. |
| 2 | **Imaging parity** | 1.5–2 pw | Skia compose, filters, derive; GIF port | Golden suite: 7 built-in templates × 6 filters. Pre-encode RGBA vs Go-generated PNG goldens: max channel diff ≤ 2 (calibrate). The colour-matrix offset scale is settled by test. GIF: frame count, delays, ≤ 256 colours, PSNR ≥ 35 dB vs source frames. CI artifact report. |
| 3 | **Native UI on simulators** | 3–4 pw | WPF, tokens, all screens + closed, maintenance, operator; sim drivers; sim payment | FlaUI smoke attract→done green on `windows-2025`; screenshot set vs the React kiosk signed off by the owner; reduced-motion verified; transition frame pacing checked on the bench PC |
| 4 | **API: identity, heartbeat, config, commands, payments, events + console** | 3–4 pw | §7.5 | `go test -race -count=1 ./...` green. A sim booth enrols with a code, heartbeats, receives a config change ≤ 60 s later and applies it at idle, executes `restart_app`, completes a **test-mode QRIS** payment, and is locked out one heartbeat after revoke. The Go agent's frames sync still gets 200 with the shared token. `gh workflow run api.yml` run URL. |
| 5 | **Real drivers on HIL** | 3–5 pw | Canon driver (private repo); spooler port + spool job id; relay; hot folder; webcam; doctor; contract suites on hardware | `refs/booth-hil-<date>.md` with numbers: shutter→file p95 (target ≤ 2.5 s); live-view fps; 200 consecutive captures without reconnect; unplug→recover ≤ 10 s. **Printer:** 4R, strip (mode decided) and 6×8 printed and measured; status bits observed for paper-out and door-open; `JOB_STATUS_PRINTED` timing vs physical output; DEVMODE round-trip. Relay timing recorded. 4 h soak with real camera + sim printer, zero crashes. 50 real prints: ledger = RFID counter delta. |
| 6 | **Supervisor, Launcher, OTA, vendor packs** | 2–3 pw | §8 | Drill log on the bench PC: (a) idle update, ≤ 2 min off attract; (b) update requested mid-session → deferred to session end; (c) App that throws at start → auto rollback ≤ 5 min, selling again; (d) self-test failure → never swapped; (e) Supervisor crash after swap → SCM `--rollback` path; (f) power cut during download and during swap → consistent version; (g) tampered zip, tampered manifest, below-floor replay → refused; (h) GitHub unreachable → selling unaffected; (i) PowerShell signature verification proven. |
| 7 | **Installer & lockdown** | 1–2 pw | §8.8, Appendix B, runbook, switch scripts | Fresh Win11 Pro → selling in ≤ 60 min, timed. Reboot and power-loss → attract unattended. Touch-gesture escape test fails (no desktop reachable). Breakout needs keyboard plus admin. Video and checklist. |
| 8 | **Pilot** (one outlet) | 2–4 wk calendar | Live QRIS (or staff-unlock-only if Xendit is still blocked); Go agent disabled but installed | ≥ 300 sessions or 14 days: zero lost payments (every Xendit settlement ↔ a paid session, or flagged late/refunded); ledger reconciles with the RFID counter at roll change; ≤ 1 non-media staff intervention per 100 sessions; no update during a session (events prove it); ≥ 99.5% crash-free sessions |
| 9 | **Cutover & clean-up** | 0.5–1 pw | Channel to all booths; unset `BYKAMI_BOOTH_TOKEN`; archive `agent/` + `apps/kiosk/`; README/STATUS/AGENTS/`refs/` updated | API answers 503 on the shared token; docs merged |

**Total:** about 16–27 person-weeks of build, plus a 2–4 week pilot. Phases 1–3 need no hardware and no owner blockers. Phase 5 needs the EDSDK approval; the hot-folder/relay path lets Phase 5 start without it. Phase 8 needs Xendit live, or a pilot without QRIS.

---

## 11. Test strategy

| Layer | What | Where |
|---|---|---|
| Unit (portable) | Ported Go invariant tests (Appendix A), update planner, manifest verification, config precedence, outbox, PIN lockout | `net10.0`: Mac, ubuntu, windows |
| Schema compatibility | .NET vs Go `sqlite_master` equality; Go smoke on a .NET-created DB; migration rules linter (no DROP/RENAME/rebuild) | CI |
| Golden images | Compose per template × filter vs Go PNG goldens; GIF structural + PSNR | CI (portable) |
| Device contracts | One suite per role; sims always; real devices via `BYKAMI_HIL` | windows CI / bench |
| API contract | Booth client vs a real `api` binary on temp SQLite (enroll → heartbeat → config → payment test mode → events → revoke) | CI `contract` job |
| UI E2E | FlaUI drives attract → pay (sim) → capture (sim) → print (sim) → done; screenshots archived | `windows-2025` |
| Soak | 24 h sims loop on the bench PC; 4–8 h real camera | bench |
| Update drills | Phase 6 list (a)–(i), rerun before every Launcher change | bench |
| Pilot reconciliation | Daily: Xendit settlements ↔ `booth_payments` ↔ sessions ↔ print events ↔ ledger | API report |

---

## 12. Cutover and rollback from the Go agent

- **Assumption [A]:** no booth takes real money on the Go agent. It has no live provider, and nothing has been committed since 2026-09-14. If that's wrong, see **OPEN Q4**.
- **Install:** native goes onto the pilot booth over the Go layout. The same data root and DB; migrations are additive, so Go can reopen them.
- **`switch-to-native.ps1` / `switch-to-go.ps1`:** both idempotent.
  - Stop/disable one service and enable/start the other.
  - Assigned Access config ↔ Chrome Startup shortcut.
  - Data is untouched.
- **Rollback ladder:**
  1. Admin pins the previous native version: normal OTA, minutes.
  2. Automatic rollback (probation or crash loop).
  3. `--rollback` via the Launcher.
  4. `switch-to-go.ps1`: last resort, cashier payment only (§7.6).
- **Shared token** stays on the API until the pilot is accepted, so step 4 keeps frames working.

---

## 13. Risks, unknowns, assumptions

### 13.1 Is a rewrite the right call? (steel-manned alternative)
- **The alternative:** keep the Go core, which is tested, has the invariants and is cross-compiled. Replace Chrome with a ~100-line WebView2 host. Add EDSDK to Go **without cgo** via `syscall` lazy DLLs and `syscall.NewCallback`, the same technique the spooler already uses (`spooler_windows.go`), on a locked OS thread with a message loop.
- **Cost:** a fraction of 16–27 person-weeks.
- **What it doesn't give:** a native UI (the owner's explicit requirement), one language on the booth, removal of the localhost HTTP surface, Canon's C# samples, or one imaging code path for preview and print.
- This plan proceeds with .NET because the owner asked for it. **Confirm the trade-off explicitly (OPEN Q1).**

### 13.2 Top risks

| # | Risk | Likelihood / impact | Mitigation |
|---|---|---|---|
| R1 | EDSDK application slow or refused (needs a legal entity; 2–4 weeks; acceptance not guaranteed [S7]) | M / H | Build on sims; capture through relay + EOS Utility hot folder; apply the day the entity exists |
| R2 | EOS 200D not supported by EDSDK 13.x | M / M | Test in week 1 after approval; the 250D/200D II is named supported (13.10.20 [S6]) |
| R3 | Assigned Access Win32 single-app on Pro behaves differently from the docs | M / M | Fallback A (multi-app AutoLaunch) and B (Supervisor relaunch + shell replacement) |
| R4 | Rewrite drift from Go invariants | M / H | Appendix A test port; golden images; side-by-side screenshots; pilot reconciliation |
| R5 | No Windows dev box → stalls | H / H if unaddressed | Most code `net10.0`, tested on the Mac; buy the bench PC in Phase 0 |
| R6 | DNP status bits not reported through the spooler | M / M | Wait budget + staff alert; ledger + RFID reconciliation; DNP SDK request |
| R7 | QRIS needs WAN; outlet internet is flaky | M / H | Staff-unlock policy; wired + 4G failover router (**OPEN Q17**) |
| R8 | Windows Update reboots during opening hours. 25H2 community reports say legacy GPOs are ignored ([S35]). | M / M | Active hours ≤ 18 h + deadlines + scheduled pause around peaks; the booth survives reboots (auto-logon + Assigned Access + resume), and the real harm is a reboot mid-session, so watch the pilot telemetry |
| R9 | OTA bricks a booth | L / H | Self-test, idle-only swap, probation, auto rollback, SCM failure-action net, drills |
| R10 | Canon licence breach via the public repo or releases | M / H if ignored | D13 private vendor repo and packs |
| R11 | Booth token theft (local read) | L / M | Revocation; token scoped to booth endpoints; rate limits; BitLocker |
| R12 | .NET 10 end of support (2028-11-14) | certain / L | Plan the .NET 12 LTS move in 2028 |

### 13.3 Only hardware can settle these [HIL]
1. EDSDK + 200D: session, save-to-host download, latency, live-view fps/size, reconnect, auto-power-off behaviour, the battery/AC property, the "release w/o card" requirement, AF vs MF.
2. DNP RX1HS: strip mode ((a) or (b)); `JOB_STATUS_PRINTED` semantics and timing; whether paper/ribbon/door/cutter states reach `GetJob`/`GetPrinter`; whether 2 min of wait is enough; DEVMODE store/restore of the 2-inch cut; colour match between screen preview and print.
3. Assigned Access on Pro 24H2/25H2: Win32 single-app auto-restart, the Launcher's child window allowed, gesture lock, notification suppression, breakout.
4. RS-60E3 wiring (continuity) and pulse timing; AF latency.
5. USB stability (selective suspend, hubs); BIOS auto power-on after AC loss.
6. Update timings on real disks, including Defender's first-run scan of new binaries.
7. Webcam `MediaCapture` under the managed kiosk account (privacy consent).
8. Touchscreen DPI, orientation and WPF frame pacing on the booth GPU.
9. Camera mount orientation and EXIF orientation policy.

### 13.4 Explicit assumptions
- A1: Booth PCs are x64 Windows 11 **Pro** 24H2+ with TPM 2.0, ≥ 8 GB RAM, SSD ≥ 256 GB, one touchscreen.
- A2: Per booth: one camera, one printer, optionally one relay. More than one booth per outlet is supported by the design.
- A3: No live sales on the Go agent today.
- A4: The owner can form a legal entity (it gates EDSDK and Xendit).
- A5: Prices are per outlet, with booth overrides allowed but rare.
- A6: Launch is print-only; digital delivery stays OPEN.
- A7: The console stays server-rendered Go templates.
- A8: ≤ weekly releases; ≤ 20 booths in 12 months.
- A9: Public repo → free standard Windows runners.
- A10: Fonts in `styles.css` are OFL and can be embedded.
- A11: Xendit's QR status lookup endpoint exists for the webhook fallback (confirm against the API reference during Phase 4).

### 13.5 Not verified in this research
- The DNP driver manual: the mirror blocked automated access. The paper-size list and option names are unconfirmed.
- Canon's EDSDK FAQ (404) and its model compatibility list (behind the developer portal).
- Exact current versions of CommunityToolkit.Mvvm, Serilog, xUnit v3, FlaUI and CsWin32.
- Velopack's current version and licence.
- Whether WinUI 3 builds off Windows.
- Whether the redirect host for GitHub release downloads changed (allow `*.githubusercontent.com` in any proxy).

---

## 14. OPEN questions for the owner

Each question lists the **recommended** answer first. They are grouped by when the answer blocks work.

**Before Phase 1**
1. **Rewrite or evolve?** Confirm ~16–27 person-weeks for one C#/WPF developer, plus a pilot, for a native .NET booth. *Recommend:* yes, if a C#/WPF-capable implementer is available now. Otherwise evolve Go (WebView2 shell + EDSDK via syscall; §13.1).
2. **Who builds and reviews it, and on what Windows machine?** *Recommend:* buy a second booth-spec PC as the dev/HIL bench in Phase 0.
3. **Legal entity:** when does it exist? Canon EDSDK and Xendit both require it. *Recommend:* submit the EDSDK application the same week; build on sims and relay + EOS Utility until then.
4. **Is any booth taking real money on the Go agent, or planned before the pilot?** *Recommend:* no. Freeze `agent/` and `apps/kiosk/` and treat the previous native version as the rollback target.
5. **Repo visibility:** keep it public? *Recommend:* yes, with Canon code in a private `bykami-vendor` repo and API-served signed vendor packs (D13). The alternative of making the repo private breaks anonymous release downloads.

**Before Phases 4–5**
6. **Camera body:** keep the EOS 200D (likely but unconfirmed in EDSDK 13.x) or standardise on the 250D/200D II (confirmed since 13.10.20)? *Recommend:* test the 200D first; buy a 250D only if it fails a HIL criterion.
7. **Offline/manual payment:** allow staff unlock (PIN + reason, reconciled) when QRIS or the WAN is down? *Recommend:* yes, per outlet, default off until staff are trained.
8. **Late payments** (paid after booth expiry): who refunds, and how fast? *Recommend:* the API flags it; a manager refunds through the Xendit dashboard within 1×24 h; nothing shown on the booth.
9. **Print failure policy:** *Recommend:* automatic free reprint (failed jobs already consume nothing), and staff can grant +1 copy with a reason. No cash refunds at the booth.
10. **Digital delivery at launch:** *Recommend:* **print-only**. If wanted later: cloud gallery with storage in Alibaba OSS Jakarta for residency, or Cloudflare R2 if residency isn't required, plus a WhatsApp provider. Reject the booth-served gallery through a tunnel.
11. **Outlet registry:** reuse the attendance outlets as the single list, with slug codes like `jajag`? *Recommend:* yes.
12. **Update policy:** maintenance window 22:30–09:30 outlet time? Pilot channel = 1 booth? Who approves the `release` environment? *Recommend:* yes / yes / the owner only.
13. **Authenticode certificate:** *Recommend:* ship unsigned for the pilot (integrity via the signed manifest, Smart App Control off). Buy a cloud-HSM OV certificate (≤ 460-day validity) before the fleet exceeds 3 booths, or sooner if Defender causes friction.
14. **Windows and hardware spec:** confirm Windows 11 Pro (not Enterprise/IoT), the PC model, BIOS auto power-on, and the touchscreen size, resolution and orientation.
15. **Booth roles:** two roles (staff, technician) with PINs managed centrally in the console? *Recommend:* yes.

**Before the pilot**
16. **Display orientation and resolution** (the UI layout depends on it): *Recommend:* portrait 1080×1920, if that's what the booth uses.
17. **Outlet internet:** wired, Wi-Fi or 4G? Budget for a 4G failover router? *Recommend:* wired + 4G failover.
18. **Remote technician access** (none / RustDesk / AnyDesk / Tailscale): *Recommend:* none at the pilot; the command set + diagnostics bundle + on-site visits.
19. **Retention in the cloud:** booth events 13 months, diagnostics 30 days? *Recommend:* yes. They contain no PII.
20. **"Receipt text":** printed footer, digital receipt, or nothing? *Recommend:* nothing new; it goes into the frame PNGs.
21. **Packages:** multiple per outlet at launch? *Recommend:* the native side supports N; launch with 1.
22. **Camera fault mid-session:** pause the photo timer until staff fix it, or keep "stop on first failure"? *Recommend:* pause and resume.
23. **45 s walk-away timeout** (specified, never built): *Recommend:* pre-payment screens only.
24. **DSLR motion clips from live view** (a new feature, not parity): *Recommend:* not at launch.
25. **DNP SDK:** will you ask the DNP distributor for it (media counter and status)? *Recommend:* yes, in parallel and not blocking.
26. **Camera image size:** *Recommend:* JPEG **M** to cut transfer, storage and decode time; check print quality on the bench.
27. **BitLocker (TPM-only) on booths:** customer photos and phone numbers sit on the disk of a PC in a public place. *Recommend:* yes.

---

## 15. Sources

All accessed 2026-12-19. **V** = read directly via fetch, or via search snippets consistent with the official page. **S** = secondary or community source.

| # | Fact used | Source | Status |
|---|---|---|---|
| S1 | .NET 10 LTS GA 2025-11-11, EOS 2028-11-14; .NET 11 STS GA 2026-11-10, EOS 2028-11-14 | https://dotnet.microsoft.com/platform/support/policy/dotnet-core | V (search) |
| S2 | Assigned Access editions incl. Pro; single-app UWP/Edge wording; "If the kiosk app is closed, it automatically restarts" (page updated 2026-10-08) | https://learn.microsoft.com/en-us/windows/configuration/assigned-access/overview | V (fetched) |
| S3 | `v4:ClassicAppPath` "full path to a desktop app executable"; `rs5:AutoLaunch` (desktop or UWP, one app); `AutoLogonAccount` local standard user; `BreakoutSequence` (updated 2025-09-26) | https://learn.microsoft.com/en-us/windows/configuration/assigned-access/configuration-file | V (fetched) |
| S4 | Shell Launcher editions: Enterprise/Education/IoT Enterprise only (updated 2025-03-10) | https://learn.microsoft.com/en-us/windows/configuration/shell-launcher/ | V (fetched) |
| S5 | The WMI Bridge client must run as SYSTEM (PsExec `-s`) | https://learn.microsoft.com/windows/client-management/using-powershell-scripting-with-the-wmi-bridge-provider | V (search) |
| S6 | EDSDK 13.21.10 (03/08/2026), 13.20.21 (12/05/2026), 13.10.20 adds EOS 200D II/250D, C# samples 13.9.10, Windows 10/11 32/64-bit, Linux builds | https://asia.canon/en/campaign/developerresources/camera/cap/edsdk-eos-digital-camera-sdk-release-note ; https://asia.canon/en/campaign/developerresources/camera/cap | V (fetched) |
| S7 | EDSDK free; application required; legally registered entity; Indonesia eligible; 2–4 weeks; acceptance not guaranteed | https://asia.canon/en/campaign/developerresources/camera/cap | V (fetched) |
| S8 | Canon SDK T&Cs §2(b), §2(c), §3, §4, §9, §11, §13, §14 | https://asia.canon/en/campaign/developerresources/terms-conditions-for-digital-camera-software-development-kit-sdk | V (fetched) |
| S9 | EDSDK events need a message loop on the initialising STA thread, or `EdsGetEvent` polling | Stack Overflow mirrors, e.g. "no callback from event handler canon sdk" | S |
| S10 | EOS 200D USB live view 960×640 | https://dragonframe.com/camera-setup/佳能eos_200d | S (search) |
| S11 | RS-60E3 lists the EOS 200D; 2.5 mm pinout | https://canon.ie/store/2469A002 ; https://camerahacker.com/RS60-E3_pin-out/pin-out.php | V (search) / S |
| S12 | LCUS-1 commands `A0 01 01 A2` / `A0 01 00 A1` at 9600 baud | https://gist.github.com/command-tab/8551bbe7033d6c7d4b2fa3ffa4b8067b ; seller listings | S |
| S13 | RX1 2×6 via a 4×6 page + "2 inch cut: Enable"; DNP status app reads the ribbon RFID counter | https://imagingspectrum.com/blogs/blog/how-to-print-2x6-photo-booth-strips-with-a-dnp-ds40-or-dnp-rx1-photo-printer ; https://imagingspectrum.com/blogs/blog/get-a-print-counter-for-the-dnp-rx1rx1hs | S (fetched) |
| S14 | REST limits: 60/h unauthenticated per IP; 5,000/h authenticated | https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api | V (fetched) |
| S15 | "Latest release" = newest non-draft non-prerelease by `created_at` (the commit date); list order undocumented; `per_page` max 100; get by tag | https://docs.github.com/en/rest/releases/releases | V (fetched) |
| S16 | `/releases/latest/download/<asset>` link form | https://docs.github.com/en/repositories/releasing-projects-on-github/linking-to-releases | V (fetched) |
| S17 | Artifact Signing: individuals US/Canada only; organisations US/CA/EU/UK | https://learn.microsoft.com/azure/artifact-signing/quickstart ; Microsoft Q&A threads | V / S |
| S18 | Code-signing certificates ≤ 460 days from 2026-03-01 (CSC-31) | https://cabforum.org/2025/11/17/ballot-csc-31-maximum-validity-reduction | V (search) |
| S19 | Smart App Control can be re-enabled without reinstall on recent updates | https://support.microsoft.com/windows/smart-app-control-faq-285ea03d-fa88-4d56-882e-6698afdb7003 | V (search) |
| S20 | Printing from a service: GDI with user-context caveats; GDI+/System.Drawing unsupported | https://learn.microsoft.com/en-us/archive/blogs/dsui_team/printing-from-a-windows-service | V (search) |
| S21 | XPS Print API unsupported; use the Print Document Package API (desktop) | https://learn.microsoft.com/windows/win32/printdocs/xps-printing | V (search) |
| S22 | MSIX packaged services since Windows 10 2004; conflicting reports on LocalSystem services and App Installer updates | Microsoft Q&A / Tech Community MSIX threads | S |
| S23 | Velopack per-user Setup, MSI per-machine, replaces `current`, kills processes in it, signing recommended, deltas, channels | https://docs.velopack.io/packaging/operating-systems/windows ; https://docs.velopack.io/packaging/installer | V (fetched) |
| S24 | Windows App SDK 2.0 GA 2026-04-29; patch 2.4.0 on 2026-08-13 | https://learn.microsoft.com/windows/apps/windows-app-sdk/release-channels | V (search) |
| S25 | WinUI 3 camera preview via `MediaPlayerElement` (no `CaptureElement`) | https://learn.microsoft.com/windows/apps/develop/camera/camera-quickstart-winui3 | V (search) |
| S26 | WPF in .NET 10: Fluent style fixes, still in progress | https://learn.microsoft.com/dotnet/desktop/wpf/whats-new/net100 | V (search) |
| S27 | `EnableWindowsTargeting`: compile Windows-targeted projects on Linux/macOS (compile only) | https://learn.microsoft.com/dotnet/core/tools/sdk-errors/netsdk1100 | V (search) |
| S28 | .NET 10 adds ML-KEM/ML-DSA/SLH-DSA; no Ed25519 type (inferred); open proposal | https://learn.microsoft.com/dotnet/core/whats-new/dotnet-10/libraries ; https://github.com/dotnet/runtime/issues/14741 | V (search, inferred) |
| S29 | SkiaSharp 3.119.4 (2026-05-25), 3.119.2 security hardening | https://mono.github.io/SkiaSharp/docs/releases/3.119.4.html ; https://www.nuget.org/packages/SkiaSharp | V (search) |
| S30 | Skia colour-matrix translations on a 0–1 scale natively vs 0–255 in old SkiaSharp docs | https://skia.googlesource.com/skia/+/f07b61f05a2d42fa65a5ac8e7285e75f2750dc2b/src/core/SkColorFilter_Matrix.cpp ; Xamarin SkiaSharp colour-filters doc | V (search), conflicting → test |
| S31 | ImageSharp Split License: free direct use below US$1M annual gross revenue | https://packages.nuget.org/packages/SixLabors.ImageSharp/3.1.3/License | V (search) |
| S32 | Microsoft.Data.Sqlite 10.0.3 → SQLitePCLRaw.bundle_e_sqlite3 ≥ 2.1.11; 2.1.12 exists | https://www.nuget.org/packages/SQLitePCLRaw.bundle_e_sqlite3/2.1.12 ; https://learn.microsoft.com/dotnet/standard/data/sqlite/custom-versions | V (search) |
| S33 | windows-2025 image ships .NET SDK 10.0.106/10.0.202 (Apr 2026); `windows-latest` → WS2025 + VS2026 from June 2026 | https://github.com/actions/runner-images/releases | S (mirrors) |
| S34 | Xendit `POST /qr_codes` DYNAMIC with `expires_at` (48 h default); payment callback on successful payment, not settlement; no expired/failed callbacks | https://developers.xendit.co/api-reference/qr-codes/ ; https://help.xendit.co/hc/en-us/articles/11662231496857 | V (search) |
| S35 | Active hours max 18 h; "No auto-restart with logged on users" legacy, not a CSP; 25H2 restart reports | https://learn.microsoft.com/windows/deployment/update/waas-restart ; https://learn.microsoft.com/en-us/windows/deployment/update/update-policies | V (search) / S |
| S36 | QRCoder 1.8.x, MIT | https://www.nuget.org/packages/QRCoder | V (search) |
| S37 | Canon tethering software compatibility list includes "EOS REBEL SL2/200D" | https://cam.start.canon/fa/S003/manual/html/UG-00_Before_0050.html | V (search) |

---

## Appendix A: Go → .NET invariants to port with tests

| # | Invariant | Go source | .NET home |
|---|---|---|---|
| 1 | One live session: partial unique index; second start → `AlreadyOpen` | `store/migrations/0001`, `session.Start` | Core.Sessions |
| 2 | Payment as attendant: shutter locked until settled (`ErrNotPaid`) | `session.MayFire` | Core.Sessions |
| 3 | Settlement pulled; local expiry 5 min; failed poll leaves pending; `setState` guarded `WHERE state='pending'` | `payment.Refresh`, `DefaultTTL` | Core.Payments |
| 4 | `MarkPaid`/`Close` idempotent; abandon only from `awaiting_payment`; cancel of a paid session refused | `session.go`, `httpd.go` | Core.Sessions |
| 5 | Take limit counts landed rows (`ErrTakeLimit`) | `session.MayFire`/`Takes` | Core.Sessions |
| 6 | Attribution: open session `opened_at ≤ t`, else latest closed within 20 s; orphans → `unassigned/` | `session.Attribute` | Core.Ingest |
| 7 | Ingest: size stable 500 ms + JPEG EOI `FF D9`; poll, not FS events; move then insert; content-hash dedup (discard only if the held copy exists, unless purged); recover scan at start; name `<unix>-<hash12><ext>` | `ingest.go` | Core.Ingest |
| 8 | Same-second frames ordered by `captured_at, rowid` | `photo.BySession` | Core.Storage |
| 9 | Payment ids 16 random bytes hex; `external_id` unique; `Latest` by `created_at DESC, rowid DESC` | `payment.go` | Core.Payments |
| 10 | Compose 300 dpi from originals; cover crop; per-cell filter; overlay over; white base; JPEG q95; `.part` rename | `compose.go` | Imaging |
| 11 | Preview = print (same cell aspect, crop, matrices) | `compose`, `Filters.tsx` | Imaging (one path) |
| 12 | Derivatives: long edge 2048, q85, EXIF stripped, under `derived/` | `derive.go` | Imaging |
| 13 | GIF: median cut 255 + transparency diff, still threshold 8; clip 720 @ 20 fps; sheet 400 @ 10 fps; < 2 frames → too short; skip undecodable frames | `clip/*` | Imaging |
| 14 | Purge after 7 days: originals by row, derivatives, sheets by file age, clips by row; prune empty dirs; rows outlive files (`purged_at`) | `purge.go` | Core.Retention |
| 15 | Ledger append-only (UPDATE/DELETE triggers abort); `consume` needs a job; adjust needs a reason | `0001`, `printer.go` | Core.Printing |
| 16 | Sheets vs copies vs fed: strip `perSheet` 2; 6×8 `sheetCost` 2 | `printer.go:64-81` | Core.Printing |
| 17 | Failed jobs consume nothing; interrupted jobs reattach by spool id, else fail (**new**) | `printer.go` | Core.Printing |
| 18 | Allowance = `print_copies` + settled reprints; `CopiesForSession` excludes failed; over-allowance refused | `httpd.go`, `payment.SettledReprints` | Core.Printing |
| 19 | Reprint QR reused while pending; reprint refused while a print is unclaimed | `httpd.go` | Core.Payments |
| 20 | Consent versioned; phone requires consent (CHECK); two separate unticked boxes | `0001`, `Delivery.tsx` | Core + UI |
| 21 | Framesync: cache, 5 min, SHA-256 addressed, manifest written last, safe id `[a-z0-9-]` ≤ 100, prune withdrawn, server-time skew warning; precedence builtin → synced → local (local wins) | `framesync.go` | Core.Cloud |
| 22 | Spooler: page fit ±8% in inches; no queue fallback; poll 500 ms; stalls waited through; budget = pages × duration + 2 min; give up → cancel the spool job | `spooler*.go` | Devices.Windows |
| 23 | Share token independent of session id (only if delivery returns) | `0002`, `httpd.go` | Core |
| 24 | Workers: derive batch; clip render one per pass; failures never stop selling | `main.go` | App host |

## Appendix B: Windows booth hardening checklist (installer and runbook)
- **Edition/build:** Windows 11 Pro ≥ 22621, x64; TPM on; BIOS "power on after AC loss" enabled; Secure Boot on.
- **Power:** High Performance or Balanced with never sleep or hibernate; display off at night only by schedule; USB selective suspend off; PCIe link-state power management off.
- **Windows Update:** active hours set to the widest 18 h covering opening hours; "turn off auto-restart for updates during active hours"; deadlines/grace configured; feature updates deferred (Windows Update for Business on Pro); pause before peak dates.
- **Kiosk:** Assigned Access XML applied (Launcher path, auto-logon, breakout `Ctrl+Alt+<key>`); no physical keyboard attached in normal operation; Windows touch keyboard auto-invoke off.
- **Privacy and notifications:** camera "Allow desktop apps"; notifications and tips off.
- **Security:** Smart App Control off, or signed binaries (Q13); BitLocker TPM-only (Q27); Defender on (measure hot-folder scan latency before any exclusion).
- **Diagnostics:** WER LocalDumps for the App and the Supervisor; logs kept for 14 days.
- **Camera (200D) menu:** JPEG M (Q26); colour space sRGB; auto power off disabled (plus SDK keep-alive); "Release shutter w/o card" enabled; manual focus at a fixed distance, or AF with an 800 ms relay pulse; AC coupler kit (ACK-E18 [A]); auto rotate per the mount decision.
- **Drivers:** the camera on the Windows MTP/PTP driver (never WinUSB/Zadig); EOS Utility closed unless the hot-folder fallback is in use; DNP driver from DNP; queues `DS-RX1` and `DS-RX1 cut` with Printing Defaults restored from the bench files.
- **Time:** timezone = outlet; Windows time sync on.

## Appendix C: `Tokens.xaml` sketch

```xml
<ResourceDictionary xmlns="http://schemas.microsoft.com/winfx/2006/xaml/presentation"
                    xmlns:x="http://schemas.microsoft.com/winfx/2006/xaml"
                    xmlns:sys="clr-namespace:System;assembly=System.Runtime">
  <Color x:Key="Ink">#1A1A1A</Color>   <SolidColorBrush x:Key="InkBrush" Color="{StaticResource Ink}"/>
  <Color x:Key="Cream">#F6EFE3</Color> <SolidColorBrush x:Key="CreamBrush" Color="{StaticResource Cream}"/>
  <Color x:Key="Red">#BE3A31</Color>   <SolidColorBrush x:Key="RedBrush" Color="{StaticResource Red}"/>
  <Color x:Key="Surface">#FFFCF7</Color><SolidColorBrush x:Key="SurfaceBrush" Color="{StaticResource Surface}"/>
  <Color x:Key="Muted">#6B6257</Color> <SolidColorBrush x:Key="MutedBrush" Color="{StaticResource Muted}"/>
  <!-- green #1E7A55, pink #F3C9C3, yellow #E7B23F, accent-2 #DCEBE1 likewise -->
  <Thickness x:Key="Stroke">2</Thickness> <Thickness x:Key="StrokeThick">3</Thickness>
  <CornerRadius x:Key="RadiusBtn">20</CornerRadius> <CornerRadius x:Key="RadiusMd">16</CornerRadius>
  <sys:Double x:Key="Tap">64</sys:Double> <sys:Double x:Key="ShadowOffset">4</sys:Double>
  <KeySpline x:Key="EaseOut">0.22,1 0.36,1</KeySpline>
  <FontFamily x:Key="UiFont">./Fonts/#Pretendard, ./Fonts/#Plus Jakarta Sans</FontFamily>

  <Style x:Key="ButtonPrimary" TargetType="Button">
    <Setter Property="MinHeight" Value="{StaticResource Tap}"/>
    <Setter Property="Foreground" Value="{StaticResource CreamBrush}"/>
    <Setter Property="FontFamily" Value="{StaticResource UiFont}"/>
    <Setter Property="FontSize" Value="18"/>
    <Setter Property="Template">
      <Setter.Value>
        <ControlTemplate TargetType="Button">
          <Grid>
            <Border x:Name="HardShadow" Background="{StaticResource InkBrush}" CornerRadius="{StaticResource RadiusBtn}">
              <Border.RenderTransform><TranslateTransform X="4" Y="4"/></Border.RenderTransform>
            </Border>
            <Border x:Name="Face" Background="{StaticResource RedBrush}" BorderBrush="{StaticResource InkBrush}"
                    BorderThickness="{StaticResource Stroke}" CornerRadius="{StaticResource RadiusBtn}" Padding="24,12">
              <Border.RenderTransform><TranslateTransform x:Name="Press"/></Border.RenderTransform>
              <ContentPresenter HorizontalAlignment="Center" VerticalAlignment="Center"/>
            </Border>
          </Grid>
          <ControlTemplate.Triggers>
            <Trigger Property="IsPressed" Value="True">
              <Setter TargetName="Press" Property="X" Value="4"/> <Setter TargetName="Press" Property="Y" Value="4"/>
              <Setter TargetName="HardShadow" Property="Visibility" Value="Collapsed"/>
            </Trigger>
            <Trigger Property="IsEnabled" Value="False">
              <Setter TargetName="Face" Property="Background" Value="{StaticResource SurfaceBrush}"/>
              <Setter Property="Foreground" Value="{StaticResource MutedBrush}"/>
              <Setter TargetName="HardShadow" Property="Visibility" Value="Collapsed"/>
            </Trigger>
          </ControlTemplate.Triggers>
        </ControlTemplate>
      </Setter.Value>
    </Setter>
  </Style>
</ResourceDictionary>
```
