# Native Windows booth — owner decisions (grill record)

Date: 2026-12-19 (WIB). Authority after `booth/docs/requirements.md`; the grill answers recorded here were applied to the requirements. The research plan is `booth/docs/plan.md`.

## The 27 open questions, answered

- **Q1 rewrite or evolve:** Full .NET rewrite.
- **Q2 dev/HIL bench:** Reuse the booth PC (no second PC bought).
- **Q3 legal entity + camera path:** Entity registered → submit the Canon EDSDK application now; build the camera path with the hot-folder fallback until Canon approves. Payment gateway (Xendit/QRIS) deferred; **focus camera integration first**. Q7/Q8 deferred with payments.
- **Q4 live money on Go before pilot:** No — freeze `agent/` + `apps/kiosk/`; the Go agent stays the cashier-only rollback.
- **Q5 repo visibility:** Keep the repo public; the Canon driver/EDSDK lives in the private `bykami-vendor` repo and ships as an API-served signed vendor pack.
- **Q6 camera body:** Keep the EOS 200D; test on EDSDK 13.x; 250D only if it fails a HIL criterion.
- **Hardware correction (owner):** No USB relay into the RS-60E3 jack. The camera connects by a direct USB data cable (standard Canon USB data cable). EDSDK over USB is the single shutter + capture + live-view path; no relay driver or COM-port binding at launch. Interim before EDSDK approval: digiCamControl HTTP trigger or EOS Utility into the hot folder.
- **Q7 staff unlock / Q8 late-payment refunds:** deferred with the payment gateway.
- **Q9 print failure:** Free automatic reprint (failed jobs consume nothing); staff can grant +1 copy with a reason; no cash refunds at the booth.
- **Q10 photos at launch:** Upload photos to the API at launch (owner override of the print-only recommendation).
  - **Photo retention:** 30 days in the cloud.
  - **Photo storage:** Cloudflare R2 + 30-day lifecycle expiry. (Verified 2026-12-19: $0.0185/GB-month from 2027-01-01, egress free, free tier 10 GB-month; delete-after-N-days is a free lifecycle rule, removal within ~24 h of expiry. R2 has no Indonesia location; OSS Jakarta does.)
  - **Upload content:** 2048px EXIF-stripped derivative only; no originals.
  - **Delivery at launch:** QR gallery + WhatsApp.
  - **WhatsApp sender:** WuzAPI self-hosted, next to the API, with a dedicated WhatsApp number linked by QR. Unofficial whatsmeow gateway → ban contingency required (GCPI WhatsApp app risk R37).
- **Q11 outlet registry:** Rename `attendance_outlets` → `outlets` now as the shared outlet master (2026-12-19), implemented in draft PR #108 via `0016_outlets_master.sql`.
- **Q12 update policy:** Accepted — maintenance window 22:30–09:30 outlet time, pilot channel = 1 booth, stable after 72 h clean, owner approves the release environment; urgent releases skip the window but never a live session.
- **Q13 Authenticode:** Unsigned pilot binaries (manifest signature gives integrity; Smart App Control off); buy a cloud-HSM OV certificate before >3 booths.
- **Q14 booth PC spec:** Not confirmed yet — check Windows 11 Pro x64, TPM 2.0 (`tpm.msc`), RAM ≥ 8 GB, SSD ≥ 256 GB, BIOS power-on-after-AC, touchscreen.
- **Q15 booth roles:** Staff + technician; PIN hashes in cloud config (lockout 5 failures / 5 min).
- **Q16 display:** Portrait 1080×1920.
- **Q17 outlet internet:** Wired + 4G failover router.
- **Q18 remote technician access:** None at pilot (commands, diagnostics bundle, on-site visits).
- **Q19 cloud retention:** Booth events 13 months, diagnostics bundles 30 days.
- **Q20 receipt text:** Nothing new — date + outlet go in the frame PNG.
- **Q21 packages:** Native supports N; launch with one package.
- **Q22 camera fault mid-session:** Pause the photo timer and resume when the camera is back (operator screen message).
- **Q23 walk-away timeout:** 45 s idle timeout on pre-payment screens only.
- **Q24 DSLR motion clips:** Include at launch — 5 s from the EDSDK live-view stream at 720 long edge / 20 fps through the same GIF pipeline as Go; delivered in the gallery too.
- **Q25 DNP SDK:** Ask the DNP distributor in parallel (non-blocking); the spooler stays the baseline.
- **Q26 camera resolution:** JPEG M (≈3984×2656; still above 6×8 needs).
- **Q27 BitLocker:** No BitLocker. Disk encryption is off at the pilot; customer photos and phone numbers remain on an unencrypted disk — accepted risk.
- **Location setting:** Outlet/location can be set both from the booth's operator settings (technician PIN) and in the admin console; the booth-side change needs the cloud to resolve the new outlet's config/prices, offline it is read-only.

## Consequence carried on the board

With no payment provider configured, the booth refuses to start a session ("Pembayaran belum aktif di booth ini."). The native app keeps the same payment-provider boundary; bench/dev runs `sim`, and a live pilot needs a payment decision (Xendit, or a cashier/staff-unlock provider) before it can take real money.
