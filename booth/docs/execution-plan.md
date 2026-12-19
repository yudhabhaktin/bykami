# bykami native Windows booth — execution plan

Date: 2026-12-19. Companion to `booth/docs/requirements.md`, `booth/docs/plan.md`, `booth/docs/decisions.md`.
Owner priority: **camera integration first**; payment gateway deferred. Execution uses the full native rewrite (Q1), not the Go path.

## How we work
- Coding agents implement (Codex first); Hermes writes briefs, reviews, runs gates; the owner does the hardware/vendor steps.
- Every stage ends with evidence in `~/dev/bykami-run/` (CI run URLs, logs, HIL measurements, screenshots). No stage is done on code alone.
- Work lands in `booth/` in the public repo; the Canon driver/EDSDK lives in the private `bykami-vendor` repo. `agent/` and `apps/kiosk/` stay frozen.
- Stages 1–3 run on this Mac (portable targets; Windows projects compile with EnableWindowsTargeting), CI runs the rest; hardware steps happen on the booth PC.

## Stage 0 — owner prerequisites (parallel, 1–3 weeks calendar)
1. Submit the Canon EDSDK application (registered entity); keep the receipt and date.
2. Ask the DNP distributor for the DS-RX1HS SDK.
3. Check the booth PC (plan Appendix B): Windows 11 Pro x64, TPM 2.0 (`tpm.msc`), portrait 1080×1920 touchscreen, RAM ≥8 GB, SSD ≥256 GB, BIOS auto-power-on, Smart App Control state.
4. Create the Cloudflare R2 bucket with a 30-day lifecycle rule; create the GitHub `release` environment + `BOOTH_RELEASE_KEY`; plan the WuzAPI host and a dedicated WhatsApp number.
Gate: filled checklist + receipts/photos in the run dir.

## Stage 1 — solution skeleton, storage, domain (2–3 pw) — can start now
- `booth/` projects per requirements FR-PROC; `Directory.Build.props`, `Directory.Packages.props`, `version.txt`; CI workflows (portable, windows-2025, contract skeleton).
- Port migrations `0001`–`0005` exactly; schema parity test; pre-migration backup; new `1xxx_` tables only when required.
- Port domain + invariant tests (store, session, catalog, payment sim, purge, framesync, update planner, manifest verification).
Gate: CI green; `dotnet test` on macOS; sqlite_master dump equal to Go's; Go smoke opens the .NET DB; run links filed.

## Stage 2 — camera slice (the owner's focus) (3–5 pw + HIL)
- 2a: HAL interfaces + sim drivers + hot-folder ingest + derive + GIF quantizer/encoder port + minimal WPF host on simulators (Attract → Capture → Review → Delivery; portrait 1080×1920; tokens).
- 2b: `Bykami.Booth.Devices.Canon` in the private repo: EDSDK P/Invoke, STA thread + pump, live view → WriteableBitmap, TakePicture + save-to-host (`hot/*.part` → rename), reconnect, keep-alive, error mapping, doctor, contract suite.
- 2c (while Canon reviews): bench fallback — digiCamControl HTTP trigger / EOS Utility hot-folder — proven on the booth PC.
- 2d (after approval): HIL on the real 200D via the USB data cable: shutter→file p95, live-view fps, 200 captures, unplug/recover, 4 h soak, 5 s 720p 20 fps GIF clips.
Gate: requirements §7 camera evidence; vendor pack built and copied to the bench (API-served pack lands in Stage 4).

## Stage 3 — full WPF UI + operator settings on sims (2–3 pw)
All screens, closed/maintenance, 45 s pre-payment timeout, pause-on-camera-fault, operator PIN roles staff/technician, local device settings, booth-side location/outlet change (online), operator status/doctor.
Gate: FlaUI smoke attract→done green on windows-2025; screenshot set signed off by owner.

## Stage 4 — API control plane, uploads, WhatsApp, admin console (3–4 pw)
- Booth tables on top of shared `outlets`; enrollment/token/heartbeat/config/commands/events/diagnostics; release ingestion; vendor pack serving.
- Uploads → R2, gallery, QR URL; WuzAPI sender; consent plumbing.
- Admin pages (booths, outlets, enroll/revoke, config publish, releases/channels, vendor pack upload).
Gate: contract tests vs a real `api` binary; enroll → heartbeat → config change ≤60 s → idle apply; upload → R2 → gallery opens; WhatsApp received; revoke locks out next heartbeat; Go agent frames still 200 with shared token.

## Stage 5 — printing on the real DNP + HIL (2–3 pw)
- Spooler port, job id persistence/reattach, two queues, strip mode decision, media ledger, reprint policy, DNP contract suite.
Gate: 4R, strip, 6×8 printed and measured; paper-out/door-open observed; DEVMODE round-trip; ledger reconciles (RFID delta if SDK/counter available).

## Stage 6 — OTA, installer, lockdown (2–3 pw)
- `booth.yml` release workflow, signer, updater state machine, Launcher, install-booth.ps1, Assigned Access, hardening (no BitLocker).
Gate: update drills (a)–(i) logged; fresh-PC install timed; no live session interrupted.
- Status: 6c-1a (signer + release job), 6c-1b1 (Launcher, Supervisor `--self-test`, release-key placeholder) and 6c-1b2 (Supervisor updater, `state/update.json`, `--restart-service`) have landed; updates fail closed until the owner fills `ReleaseKeys.ReleasePublicKeyPem`. Stage 6c-2 adds [first install, enrollment, Assigned Access, hardening and SCM recovery](../installer/README.md). Owner gates include key distribution, physical kiosk and printer checks, and drills (a)–(i).

## Stage 7 — pilot and cutover (after a payment-path decision)
- Pilot 1 booth (≥300 sessions or 14 days) once a payment path exists (Xendit, or a cashier/staff-unlock provider); reconcile payments/prints/ledger.
- Cutover: channel stable to all booths; unset `BYKAMI_BOOTH_TOKEN`; archive `agent/` + `apps/kiosk/`; update README/STATUS/AGENTS/refs.

## Immediate wave (start now)
1. `booth/` solution skeleton + build props + CI workflows.
2. Port migrations + store + domain tests (portable).
3. HAL contracts + sim drivers + ingest + Imaging (compose/derive/clip).
4. Minimal WPF host on sims (attract/capture/review/delivery).
5. API: booths/tokens/enroll/heartbeat/config on top of shared `outlets` (parallel).
6. Private vendor repo prep when EDSDK arrives.

## Gate
Suggested first review stop: end of Stage 2 (camera slice evidence on the real 200D) before Stage 3–6 continue.
