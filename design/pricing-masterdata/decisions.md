# Pricing master data — owner grilling decisions (2026-12-19)

Status: COMPLETE — all six decisions settled. Implementation follows `requirements.md` and `execution-plan.md`.
Research inputs: `pricing-masterdata-brief.md`, `pricing-masterdata-opus.md` (this directory). Authority order: requirements > decisions > research plan.

## Decisions

1. **Copy conflicts between landing and database** — SETTLED: **Landing copy**.
   - Landing names/descriptions/facts win where they disagree with the seed DB copy: “Pas Foto (close up)”, “Pas Foto Nikah Dinas”; Pas Foto formal headcount 1–2, 15-minute slot kept for booking grid.
   - Canonical IDs remain the existing 19 `booking_services` IDs; landing IDs are retired.

2. **Who confirms a price** — SETTLED: **Manager Save/Konfirmasi marks it verified**.
   - Manager Save or “Konfirmasi harga” is the owner-confirmed signal and allows Google structured `Offer` data. Untouched seed prices remain “belum dikonfirmasi” (shown, no `Offer`) until reviewed.

## OPEN

3. **Price-change timing/scope** — SETTLED: **Immediate, new bookings only**.
   - New bookings use the new price immediately. Existing bookings keep their booked price via price snapshot. No future-dated price scheduling. Landing updates automatically in ~3–5 minutes via build trigger.
4. **Quote-only Foto & Video** — SETTLED: **Yes to all**.
   - Photographer/videographer packages stay “Tanya harga” on the landing and public API; old reference prices (350k/500k/850k/650k) move to admin-only internal reference. Add Fotografer Studio on the landing under Foto & Video → Di studio. Close the current public reference-price leak.
5. **Multi-outlet pricing** — SETTLED: **Per outlet**.
   - Package names/descriptions are brand-wide. When outlet #2 opens, each outlet gets its own editable price (copied from Jajag at opening). Landing shows one price list per outlet, never “mulai dari”. Schema: outlet dimension via `booking_resources.outlet_id`; each outlet has its own offer rows.
6. **Booth pricing** — SETTLED: **Keep booth independent**.
   - The native self-service booth keeps its own package pricing in booth settings (`booth_configs`/native catalog); it does not follow studio MINI in master data. Retire the booth↔landing drift test; an optional price-copy link can be added later.
