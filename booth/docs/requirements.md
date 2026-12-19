# bykami native Windows booth — requirements (settled)

Date: 2026-12-19 (WIB).
Authority: this file says WHAT to build. `booth/docs/plan.md` (Opus 5.5 research) carries the design and reasoning; `booth/docs/decisions.md` carries the owner's answered grill. Where the owner overrode the plan, the decision wins.

## 1. Scope

Replace the Go `agent/` and React `apps/kiosk/` booth client with a native Windows .NET 10 application (WPF, self-contained win-x64) on the booth PC. The Go `api/` stays the cloud backend. Full rewrite.

Owner-stated priority: **camera integration first**. Payment gateway (Xendit/QRIS) is deferred out of this phase. In launch scope: photo upload + cloud gallery (R2, 30 days), QR + WhatsApp delivery (self-hosted WuzAPI), DSLR motion clips, OTA via GitHub releases. No shutter relay: the EOS 200D connects by a direct USB data cable.

Two consequences stay on the board:
- **No live payment path in this phase.** With no provider the Go agent refuses to start sessions ("Pembayaran belum aktif di booth ini."). The native app keeps the same provider boundary: bench/dev runs `sim`; a live sale needs a later payment decision (Xendit, or a cashier/staff-unlock provider). Nothing in this phase may take real money.
- **Camera needs Canon EDSDK approval.** Owner has a registered entity; the application goes in now (2–4 weeks, not guaranteed). Until approved: simulators + hot-folder fallback (digiCamControl HTTP trigger, or EOS Utility into `hot/`).

## 2. Owner decisions applied

| Area | Decision |
|---|---|
| Build | Full .NET rewrite of agent + kiosk (Q1); .NET 10 LTS, WPF, self-contained win-x64, ReadyToRun |
| Bench | Reuse the booth PC as dev/HIL bench; no second PC (Q2). Spec still to check (Q14) |
| Canon SDK | Registered entity → apply for EDSDK now (Q3); EOS 200D kept (Q6); direct USB data cable, **no USB relay** |
| Go agent | No live money → freeze `agent/` + `apps/kiosk/` (Q4); stays cashier-only rollback |
| Repo | Public; Canon driver + EDSDK in private `bykami-vendor` repo; vendor pack signed, served by the API to enrolled booths (Q5) |
| Payments | Deferred; Q7 staff unlock and Q8 late-payment/refund policy deferred with it. Q9 print failure: free auto-reprint, staff +1 copy with reason, no cash refunds |
| Photos | Upload at launch (Q10 override): 2048px EXIF-stripped derivative only; Cloudflare R2, 30-day lifecycle; QR gallery + WhatsApp; WuzAPI self-hosted (dedicated number); no originals uploaded |
| Outlets / location | Shared outlet master `outlets`, renamed from `attendance_outlets` (draft PR #108); outlet/location set from **booth operator settings (technician PIN) and admin console**; booth-side change needs the cloud to resolve config |
| Updates | Window 22:30–09:30 outlet time; pilot channel = 1 booth; stable after 72 h clean; owner approves the release env; urgent skips window, never a live session (Q12) |
| Signing | Unsigned pilot binaries, Smart App Control off; Authenticode cert before >3 booths (Q13) |
| Booth UI/policy | Portrait 1080×1920 (Q16); roles staff + technician, PIN hashes in cloud config (Q15); 45 s walk-away timeout on pre-payment screens only (Q23); camera fault mid-session pauses the timer and resumes (Q22); DSLR motion clips at launch (Q24 override); one package at launch (Q21); no new receipt text — date + outlet in frame PNG (Q20) |
| Ops | Wired + 4G failover (Q17); no remote desktop at pilot (Q18); events 13 months, diagnostics 30 days (Q19); BitLocker **off** (Q27 override); DNP SDK requested in parallel (Q25); camera JPEG M (Q26); free auto-reprint (Q9) |

## 3. Functional requirements

### FR-PROC — processes, storage, IPC
1. Solution `booth/` in the repo per plan §4: Core, Imaging, Devices.Sim, Devices.Windows, App (WPF), Supervisor (Windows service), Launcher (AOT), tests, tools/Bykami.Booth.Sign; Canon pieces live in the private repo.
2. App runs in the kiosk user session and owns UI, domain, `booth.db`, choose devices. Supervisor runs LocalSystem and owns enrollment, heartbeat, config signal, commands, update, watchdog. Launcher at a stable path resolves the current version and starts the App.
3. IPC is one named pipe `bykami-booth`, JSON lines; ACL SYSTEM/Administrators full, Users read/write, deny NETWORK; server verifies the client image path.
4. Data root `%ProgramData%\Bykami\booth` with the existing layout (`hot/ sessions/ unassigned/ derived/ sheets/ clips/ frames/`); SQLite pragmas WAL, `synchronous=NORMAL`, `foreign_keys=ON`, `busy_timeout=5000`; single writer.
5. Migrations: port `0001_sessions_and_photos.sql`, `0002_share_links.sql`, `0003_clips.sql`, `0003_reprints_and_cut.sql`, `0004_sheet_clips.sql`, `0005_access.sql` under their exact names/order. New .NET migrations start `1xxx_`, additive only (no DROP/RENAME/table rebuild/CHECK changes/new enum values in existing columns), and must keep the Go agent working. Pre-migration backup with `VACUUM INTO` (keep 3).
6. No localhost HTTP server. UI state comes from in-process observables; UI state that lived in `localStorage` moves to SQLite (`sessions_ui`: `photo_deadline_at`, `cut`).
7. Worker cadences: ingest 500 ms, print queue wake + 5 s tick, derive batch, clip one per pass, purge hourly, framesync 5 min, outbox backoff, device probe 30 s.

### FR-HAL — hardware abstraction
1. Interfaces per plan §5.1: `IDevice`, `ICamera`, `IShutterTrigger` (optional/extension), `IPrinter`, `IPaymentProvider`, `IDeviceDriver`; `DeviceDescriptor`, `DeviceHealth`, capability records.
2. Roles: Camera, Trigger, Printer, PaymentTerminal, Scanner (last two extension points only at launch).
3. Discovery at startup, on USB arrival (debounced 2 s) and on demand; inventory (EDSDK cameras, MediaCapture devices, print queues, serial ports) reported in heartbeat when its hash changes.
4. Binding precedence: local technician override > cloud desired driver > automatic when exactly one candidate > Missing.
5. Simulators `sim-camera`, `sim-printer`, `sim-payment`; refused in production unless cloud config allows sim; yellow "MODE UJI COBA" banner whenever a sim is bound.
6. Health, doctor and diagnostics per plan §5.7 (edition/build, timezone, disk, USB selective suspend, camera checks, printer queues/page sizes, network, credential; WER LocalDumps; diagnostics bundle never includes photos, phone numbers or tokens).
7. One contract test suite per role; sims run in CI; real drivers run the same suite when `BYKAMI_HIL` is set.

### FR-CAM — camera, capture, clips (owner focus)
1. Primary driver `canon-edsdk` (private repo): P/Invoke EDSDK 13.x on one dedicated STA thread with a message pump; callbacks rooted; every EDSDK call marshalled onto that thread.
2. Live view: EVF output to PC; `EdsDownloadEvfImage` loop ≤30 fps; decode off the UI thread into a `WriteableBitmap`; 960×640 on the EOS 200D.
3. Capture: `TakePicture`/shutter press; save-to-host (`SaveTo=Host`, `EdsSetCapacity`); download on `DirItemRequestTransfer` into `hot\canon-<nano>.jpg.part` → complete → rename → nudge ingest. No separate photo path: ingest stays the only writer.
4. Settings: JPEG **M** (owner Q26), sRGB; camera menu checklist (manual focus at fixed distance or AF; release shutter w/o card enabled; auto power off off; AC coupler; orientation per mount).
5. Reconnect: on shutdown event or error release and rediscover every 2 s; keep-alive `ExtendShutDownTimer` every 60 s; camera fault mid-session = pause the photo timer and resume after recovery (Q22), with operator-screen message.
6. Doctor: EDSDK binding, no WinUSB/Zadig-bound device, EOS Utility not holding the camera, battery/AC, quality/colour space, firmware.
7. Fallback drivers: `hotfolder` + `http-trigger` (digiCamControl-compatible URL) or EOS Utility remote-shooting into `hot/`; `webcam-mf` via MediaCapture as preview/capture fallback. No relay driver at launch; no relay hardware.
8. Clips at launch (Q24 override): 5 s from the live-view stream at 720 long edge, 20 fps; GIF via the ported Go quantizer (median cut 255 + transparency, still threshold 8, <2 frames = too short, skip undecodable frames); served and uploaded with the gallery.
9. Ingest: poll 500 ms; wait for size stable 500 ms AND JPEG EOI `FF D9`; move then insert; content-hash dedupe; attribution (open session `opened_at ≤ t`, else latest closed within 20 s; orphans → `unassigned/`); startup recovery scan; name `<unix>-<hash12><ext>`.
10. HIL acceptance: shutter→file p95 ≤ 2.5 s; live-view fps measured on the booth PC; 200 consecutive captures without reconnect; unplug→recover ≤ 10 s; 4 h soak real camera + sim printer, zero crashes; clip renders and plays.

### FR-IMG — imaging
1. Compose at 300 dpi from originals; cover crop per cell; per-cell filter; overlay over photos; white base; JPEG q95; `.part` then rename.
2. Preview and print share one Skia pipeline (preview at screen res) so they agree by construction.
3. Derivatives: long edge 2048, q85, EXIF stripped, `derived/`.
4. Templates: built-in + framesync-synced + local; local wins; PNG artwork with flood-filled holes; `print_dpi` follows the viewed template; below-300-dpi warning.
5. Filters: Go's 4×5 colour matrices (0–1) via SkiaSharp `SKColorFilter.CreateColorMatrix`; settle the offset scale by golden test.
6. Golden suite: 7 built-in templates × 6 filters vs Go-generated PNGs (max channel diff ≤ 2, calibrate); GIF PSNR ≥ 35 dB vs source.
7. GIF quantizer/encoder ported from `agent/internal/clip`.

### FR-PRINT — DNP DS-RX1HS
1. `spooler` driver (Devices.Windows, P/Invoke gdi32/winspool): queues `DS-RX1` and `DS-RX1 cut`; per-queue page-size check ±8 % in inches; never fall back to the other queue.
2. Persist `StartDoc` spool job id + queue on `print_jobs` (migration `1001_spool_job.sql`); reattach after restart; mark failed only if the job is gone.
3. Strip mode per printer: `DriverPairs2x6` vs `App4x6TwoUp` (HIL); two-queue cut via per-queue DEVMODE; use Printing Defaults; restore captured DEVMODE at install.
4. Poll `GetJob` every 500 ms; wait through stalls; budget pages × duration + 2 min; give up by cancelling the spool job before reporting failure.
5. Media ledger append-only; consume on done only; failed jobs consume nothing; stock roll 700, low warning at 50; consume needs a job, adjust needs a reason.
6. Allowance: `print_copies` + settled reprints; `CopiesForSession` excludes failed; over-allowance refused. Failed print → free auto-reprint; staff can grant +1 copy with reason; no cash refunds (Q9).
7. Layout timings: 4R 1200×1800 12.4 s; strip 600×1800 12.4 s ×2 per sheet; 6×8 1800×2400 22 s, sheet cost 2.
8. HIL on RX1HS: 4R, strip, 6×8 printed and measured; paper-out/door-open status observed; DEVMODE round-trip; 50 prints ledger = RFID delta if DNP SDK/media counter available.
9. DNP SDK requested in parallel (Q25); if delivered may add media counter/status; non-blocking.

### FR-UI — screens, tokens, operator
1. Screens 1:1 port: attract, frame, pay, capture, review, delivery, done; plus closed, maintenance, operator. Indonesian copy; constants: 5 s / 3 s countdowns, hold 1.4 s, flash 320 ms, pay poll 2 s, done reset 12 s.
2. Portrait 1080×1920 (Q16); tokens from `apps/kiosk/src/styles.css` → `Tokens.xaml`; flat hard shadows, no gradients; embedded OFL fonts; Segoe Script for `.hand`.
3. Touch: 64 px tap targets, cursor hidden, on-screen numeric keypad (no Windows touch keyboard), panning settings, reduced-motion respected.
4. 45 s walk-away timeout on pre-payment screens only (Q23); operator entry = 3 s long-press hidden corner or Ctrl+Shift+F12 → PIN pad.
5. Operator roles (Q15): staff (status, load roll, adjust media, test print, retry/cancel stuck job, restart app, temp close/open); technician adds device bindings/settings, enrollment, doctor, network, logs, exit to Windows. PIN hashes from cloud config (PBKDF2-SHA256 ≥ 600k, lockout 5 failures/5 min); local technician PIN before enrollment; offline-editable set as in plan §9.2.
6. Location/outlet: settable in booth operator settings (technician PIN) and in admin console (owner decision); booth-side change requires the cloud to resolve the new outlet's config; offline it is read-only.
7. No payment provider: session start refuses with "Pembayaran belum aktif di booth ini." (or pay-at-cashier copy); sim only when explicitly configured.

### FR-PAY — boundary only (deferred)
1. `IPaymentProvider` boundary (`qris-cloud`, `staff-unlock`, `sim`) stays in the design; `qris-cloud` and `staff-unlock` are **out of scope this phase**.
2. `sim` only in dev/bench, with banner. No live provider; no real money.

### FR-UPLOAD — photos, gallery, WhatsApp (launch scope)
1. Session done enqueues upload of chosen photos' 2048px derivatives and clip GIFs (derivative only; never originals).
2. API: `POST /v1/booth/uploads` → presigned PUT → `POST /v1/booth/uploads/{id}/complete`; idempotency by SHA-256; API holds R2 credentials; booth uses its token.
3. R2 bucket private; 30-day lifecycle delete rule; API keeps metadata; gallery `gallery.bykami.id/g/<token>` serves via API; Delivery QR encodes that URL.
4. Outbox in SQLite; async, full-jitter exponential backoff (base 1 s, cap 5 min); never on the session critical path; local purge waits for upload ack.
5. WhatsApp: optional phone + consent on Delivery → API sends gallery link through self-hosted WuzAPI (dedicated number); sender credentials never on the booth; failures retried/logged, never block Done.
6. Consent: two unticked boxes as in `Delivery.tsx`; `ConsentVersion` stays `kiosk-consent-2026-07` until the text changes.
7. Phone numbers masked in logs; diagnostics exclude photos and phone numbers.

### FR-API — cloud contract and admin
1. Identity: single-use 8-char enrollment code (60 min) minted by a manager with re-auth; booth exchanges it for `{booth_id, token}`; token DPAPI LocalMachine on the booth; API stores SHA-256; revoke per booth. Legacy shared `BYKAMI_BOOTH_TOKEN` accepted only for frames/templates until cutover.
2. Every booth request: `Authorization: Bearer`, `Bykami-Booth-Version`, `Bykami-Booth-Component`, `User-Agent`, `Idempotency-Key` on creation POSTs; responses carry `server_time`; error envelope `{error, code?}`.
3. Endpoints: `POST /v1/booth/enroll`, `POST /v1/booth/heartbeat` (30 s ±5 s jitter; 120 s after 10 failures), `GET /v1/booth/config` (ETag = version; 5 min), existing frames/templates unchanged, `POST /v1/booth/events`, `POST /v1/booth/diagnostics`, uploads + gallery, `GET /v1/booth/releases/stable`, vendor pack download. Payment endpoints remain designed but inactive this phase.
4. Heartbeat payload per plan §7.3 (versions, app state, update state, config applied/pending, device health, media, queues, disk, inventory hash + list on change, acks); response: `server_time`, interval, `min_version`, booth/outlet, `config_version`, `release`, `vendor`, `commands`.
5. Commands idempotent one-shots with expiry: `reload_config`, `resync_frames`, `clear_cache`, `doctor`, `collect_diagnostics`, `restart_app`, `reboot`; wait for idle unless `force` (manager).
6. Config resolution server-side: defaults ← outlet ← booth; versioned `booth_configs` (scope global|outlet|booth); shared `outlets` table.
7. API migrations (Go): `outlets` is the renamed `attendance_outlets` table. Add tables for booths, tokens, enrollments, status, commands, configs, releases/channels, vendor packs, uploads, events. `booths.outlet_id` references `outlets`.
8. Admin console (Go templates): booths list/detail, create, enroll code (manager+re-auth), revoke, assign outlet/location, desired drivers, commands, config publish, releases/channels/pin, vendor pack upload, outlets CRUD over shared `outlets`; roles per plan §7.5.
9. Release ingestion: API polls GitHub every 10 min for `booth-v*`, verifies signed manifest, stores; desired = pin ?? channel (`pilot`, `stable`).
10. Contract tests against a real `api` binary on temp SQLite.

### FR-CFG — configuration
1. Device-local `device.json`: hardware bindings (camera match, driver ids, printer queues, strip mode, webcam id), hot-folder path, data root, display rotation/scale, volume, API base URL, local technician PIN bootstrap, log level, sim flags.
2. Cloud config: outlet/location, opening hours/closed dates, open/closed override, catalog/packages/prices, features (digital delivery, clips, payment mode), consent version, retention days, texts, desired drivers, staff/technician PIN hashes, update window, heartbeat interval.
3. Hardware precedence: local technician > cloud desired > auto single candidate > Missing; console shows local override.
4. Cloud config is cache-not-dependency: last applied snapshot; never built-in defaults when unreachable; applied only at idle; a live session keeps its package snapshot.
5. New config version: heartbeat signals; App fetches with ETag, validates, stores; applies at idle; reports `applied_version`.

### FR-OTA — packaging and updates
1. Release `booth-v<semver>` assets: `bykami-booth-<v>-win-x64.zip` (app/, supervisor/, launcher/), `bykami-booth-<v>.manifest.json`, `bykami-booth-<v>.manifest.sig` (ECDSA P-256, P1363).
2. New `BOOTH_RELEASE_KEY` in GitHub environment `release`; public key compiled into Supervisor, Launcher, installer, API env; signed message `"bykami-booth-manifest-v1\n" + manifest bytes`.
3. Manifest fields: type, product, version, commit, created_at, min_secure_version, hal_version, requires, files (size, sha256), migrations, launcher_sha256.
4. Workflow `.github/workflows/booth.yml`: ubuntu portable tests, windows-2025 build + tests (+FlaUI smoke), contract job, release job on main behind `environment: release`; `gh release create booth-v<v> --latest=false`.
5. Supervisor updater state machine per plan §8.6: verify, download+resume, safe extract, `--self-test` on a DB copy, wait for idle, swap via `current-version` + `ChangeServiceConfig`, probation 10 min, rollback, `bad` list, SCM failure action `--rollback`, failureflag 1.
6. Versions under `C:\Program Files\Bykami\Booth\versions\<v>\`; update state `%ProgramData%\Bykami\booth\state\update.json` written atomically.
7. First install `install-booth.ps1`: preflight, fetch release via API, verify signature + SHA-256 in PowerShell, lay out, ACLs, service, print queues check, hardening (Appendix B, minus BitLocker), enrollment, Assigned Access applied as SYSTEM, disable Go agent, reboot.
8. Rollout: window 22:30–09:30 outlet time (Q12); pilot = 1 booth; stable after 72 h clean; owner approves release env; urgent skips window but never a live session; `min_version` floor (426) + signed `min_secure_version`; unsigned pilot (Q13).
9. Update drills (a)–(i) per plan §10 phase 6 logged as evidence.

### FR-RETENTION
1. Local: originals, sheets, clips purged after 7 days; uploadable derivatives wait for server ack before purge; rows outlive files (`purged_at`).
2. Cloud photos/clips: R2 30-day lifecycle (owner); API metadata tracks expiry.
3. Booth events 13 months; diagnostics bundles 30 days (Q19).

## 4. Non-functional requirements
- **Offline-first:** no WAN in shoot→print; frames/config caches; outbox; heartbeat backoff; no cloud call on the session critical path.
- **Security:** DPAPI LocalMachine token; pipe ACL; diagnostics never include photos/phones/tokens; phones masked in logs; no secrets in public repo; pinned actions; Canon vendor pack from private repo, signed; release manifest verified.
- **Performance:** ReadyToRun cold start; live view ≤30 fps; capture p95 ≤2.5 s; print waits per FR-PRINT; UI at 1080×1920 portrait.
- **Reliability:** watchdog and crash recovery; print-job reattach; ingest recovery; WER LocalDumps; update self-test, probation, rollback.
- **Compatibility:** SQLite schema byte-compatible with Go; `agent/` frozen and restartable until cutover.
- **Testing:** unit, schema parity, golden images, contract, FlaUI E2E, HIL contract suites, soak, update drills, pilot reconciliation (plan §11).

## 5. Out of scope / deferred
- Xendit/QRIS activation and payment endpoints; staff unlock; late-payment/refund handling (Q7, Q8).
- BitLocker (Q27), remote desktop (Q18), Authenticode at pilot (Q13), USB relay shutter.
- Uploading originals; multiple packages at launch (one package).
- Multi-vendor camera support beyond EDSDK + webcam + hot folder (HAL extension points stay).

## 6. Open items to close
- Verify booth PC spec (Q14): Windows 11 Pro x64, TPM 2.0 (`tpm.msc`), portrait 1080×1920, RAM/SSD, BIOS AC power-on, Smart App Control state.
- Submit EDSDK application with the registered entity; keep the receipt.
- Payment path before any live pilot (Xendit vs cashier/staff unlock).
- WuzAPI host + dedicated WhatsApp number; R2 bucket + 30-day lifecycle; `gallery.bykami.id` DNS; API uploads/gallery + WhatsApp sender.
- DNP SDK request.

## 7. Acceptance evidence (camera slice first)
- CI green on `portable`, `windows` (windows-2025) and `contract`.
- SQLite schema dump equals Go's (excluding `1xxx`); Go smoke opens a .NET-created DB.
- Booth PC, EOS 200D over the direct USB cable: live-view fps, capture→file p95 ≤2.5 s, 200 consecutive captures, unplug→recover ≤10 s, 4 h soak, clips render/play.
- Upload: derivative to R2 through the API, gallery URL opens, 30-day lifecycle present; WhatsApp message arrives via WuzAPI.
- OTA drills (a)–(i), installer run on a fresh PC, pilot reconciliation.
