# Native Windows booth — decision record

Date: 2026-12-19. Status: accepted by the owner; execution started.

The booth client — the Go `agent/` binary and the React `apps/kiosk/` running in
Chrome — is replaced by a native Windows .NET 10 WPF application under `booth/`.
The Go `api/` stays the cloud backend. This record supersedes the client-toolchain
choices in `design/kiosk.md` (no Electron; gphoto2 at arm's length; the pure-Go
cross-compile) for the booth PC: with .NET, Canon EDSDK needs no cgo and becomes
the camera driver.

## Why

- Hardware control without a browser or vendor tether workarounds: EDSDK over a
  direct USB cable gives shutter, save-to-host and live view on the EOS 200D.
- One language and one process tree on the booth; one imaging path for preview
  and print; a native touch UI at portrait 1080×1920.
- Hardware abstraction (camera, printer, trigger, payment, future scanner) so a
  new device is a driver, not a rewrite.
- Cloud-controlled identity, config, releases and photo delivery; offline-first
  on the session path.

## Settled decisions (owner, 2026-12-19)

- Full rewrite, not evolution: .NET 10 LTS, WPF, self-contained win-x64.
- Camera first: EOS 200D over a direct USB data cable via Canon EDSDK; no USB
  relay. Until Canon approves the application: simulators and hot-folder
  fallback (digiCamControl HTTP trigger or EOS Utility).
- Canon's SDK terms require a legally registered entity and object-code-only,
  country-limited distribution; the EDSDK code and binaries live in the private
  `bykami-vendor` repo and arrive as a signed vendor pack — never in this public
  repo or its releases.
- Payments deferred (Xendit/QRIS not in this phase); the booth never takes real
  money until a provider exists. `agent/` and `apps/kiosk/` are frozen and stay
  the cashier-only rollback.
- Photos upload at launch: 2048px EXIF-stripped derivatives only, Cloudflare R2
  with a 30-day lifecycle; QR gallery + WhatsApp via a self-hosted WuzAPI.
- DSLR motion clips at launch (5 s, 720 long edge, 20 fps GIF from live view).
- Shared outlet master `outlets`, renamed from `attendance_outlets` (draft PR #108); outlet/location is set in the admin console and on the
  booth (technician PIN, online).
- OTA: own updater from `booth-v*` GitHub releases, signed manifest (new ECDSA
  P-256 key), maintenance window 22:30–09:30 outlet time, one-booth pilot,
  unsigned pilot binaries.
- No BitLocker at the pilot; staff + technician roles; 45 s pre-payment timeout;
  camera fault pauses the timer.

## Authority

- `booth/docs/requirements.md` — settled requirements; wins on conflict.
- `booth/docs/decisions.md` — owner's grill answers (2026-12-19).
- `booth/docs/plan.md` — deep-research plan (Opus 5.5, 2026-12-19).
- `booth/docs/execution-plan.md` — stages 0–7 and gates.

## Consequences

- Without a payment provider the booth refuses to start a session; the bench runs
  on `sim`. A live pilot needs a payment decision first.
- EDSDK approval takes 2–4 weeks and is not guaranteed; the camera slice starts
  on simulators and the hot-folder fallback.
- `agent/` and `apps/kiosk/` stay frozen and are the rollback until cutover.
