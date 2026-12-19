# Pricing master data — requirements

Authority order: this file > `pricing-masterdata-decisions.md` > `pricing-masterdata-opus.md`.
Date settled: 2026-12-19. Basis: Opus schema research + owner grilling (six decisions).

## Functional requirements

- **FR-1 Catalog model.** Split brand-level content (`catalog_groups` for display groups/tabs and notes; `catalog_packages` for package name, description, prints, group, order) from sellable offers. Reuse `booking_services` as the per-room offer table: keep its id, room/resource, price, per-person flag, duration, buffer, headcount, booking mode, active; add `package_id` and `price_display` (`shown`/`quote`).
- **FR-2 Canonical identity.** The existing 19 `booking_services` ids are the canonical package ids and remain booking references. Retire the landing's duplicate 18 ids. Existing room/calendar/backdrop links stay intact.
- **FR-3 Copy.** Where landing and seed copy disagree, landing copy wins (owner decision 1): names `Pas Foto (close up)` and `Pas Foto Nikah Dinas`; landing descriptions/wording; prints from landing; Pas Foto formal headcount 1–2 and 15-minute slot length. Photobox package name is bare (`Y2K`, `Vintage`, `Maroon`, `LIGHTING`) with the group heading/sr-only prefix supplying “Photobox”.
- **FR-4 Sales units.** Keep `price_per_person` for per-person total calculation; derive `per 2 orang` label from fixed headcount 2, flat per-session from other ranges. `price_display = 'quote'` only for `booking_mode = 'chat'`; quote rows carry an internal reference price that is **never** exposed publicly.
- **FR-5 Admin `/master-data` pricing.** Add a “Paket & harga” section beside the existing “Background” section in the no-JS admin master data page. Managers can edit price, unit (`per sesi` / `per orang`), package name, description, prints, duration, headcount, order within group, active, and (chat packages only) display `shown`/`quote` + internal reference price. Staff can view read-only. Locked: slug, room, web↔chat mode, buffer, group assignment/name/note, creating packages, deleting.
- **FR-6 Price-change confirmation.** Changing price/unit/display renders a no-JS confirmation card with old → new, % change, a warning for >50% change or <Rp 5.000, stating that new bookings get the new price now, existing bookings keep their booked price, and the landing updates in ~3–5 minutes. Manager Save/Konfirmasi is the owner-confirmed signal for structured data; untouched seed prices remain “belum dikonfirmasi”.
- **FR-7 Audit/price history.** Every pricing/package edit writes an append-only `catalog_changes` row (operator, timestamp, package/service, before/after JSON, optional reason) in the same transaction; the latest row id is the catalog revision. Revisions guard concurrent edits; price history is visible in admin.
- **FR-8 Booking price snapshot.** Bookings store the price, per-person flag and total at booking time so later price changes never reprice history. Public API/drop-in paths must never leak quote reference prices; only shown prices are sent to clients.
- **FR-9 Photo & Video quote-only.** Photographer/videographer packages stay `chat`/quote-only on landing/public API; reference figures (350k/500k/850k/650k) are admin-only. Add `Fotografer Studio` to the landing under Foto & Video → Di studio. Close the current public API reference-price leak.
- **FR-10 Landing single source.** Landing packages and prices come from the API catalog via the site build (catalog JSON pulled from `https://app.bykami.id/v1/booking/services` with a cache-buster), not from hand-maintained `studio.ts` literals. Build failure must fail the deploy rather than silently use a stale fixture. Tests cover fixture build + live contract; JSON-LD Offer only for manager-confirmed prices; quote prices never appear in HTML/JSON-LD/llms.txt. Landing copy/group notes match catalog groups.
- **FR-11 Publishing and status.** Admin save triggers the GitHub Actions Deploy sites workflow (or an explicitly configured equivalent) so the landing updates in ~3–5 minutes; admin shows the landing’s catalog revision vs admin revision and a re-publish action. If publishing is unavailable, the UI must say so rather than claim success.
- **FR-12 Outlet readiness.** Schema supports per-outlet pricing without rework: outlets come from shared `outlets` master (PR #108) via rooms (`booking_resources.outlet_id` in phase 2 if not yet merged); each outlet gets its own offer rows for brand packages; landing/admin show one price list per outlet when there is more than one, never “mulai dari”. Phase 1 UI hides the outlet selector until ≥2 outlets have rooms.
- **FR-13 Booth independence.** Self-service booth pricing stays in booth settings; do not link booth price to studio master data; retire the booth drift test that parsed `studio.ts`.

## Non-functional requirements

- **NFR-1** SQLite STRICT, forward-only transactional migration; do not rebuild `booking_services` (FK from `bookings` makes rebuild impossible). Use triggers for rules that may change later; additive columns only.
- **NFR-2** Admin remains no-JS, strict CSP, CSRF on every POST, 48px controls, accessible focus/labels; master data routes staff-only for reading, `managerOnly` for mutations (backdrops stay staffOnly per existing).
- **NFR-3** No secrets/tokens in source; GitHub dispatch token, if used, lives only in server environment/secret store; never print it.
- **NFR-4** Existing confirmed booking(s), resource calendar mappings and current public prices must survive migration; existing production migrations 0001–0018 untouched. Migration numbers must be renumbered at merge if colliding with open outlet/booth-draft PRs.
- **NFR-5** No new backend dependencies. Automated checks: `go test ./...`, `go vet ./...`, `pnpm -r typecheck`, `pnpm -r build`, `pnpm test`; browser checks at desktop/mobile widths; admin no scripts.
- **NFR-6** Keep existing admin/landing visual system (by KAMI cream/ink, Geist, 48px, responsive) and production release path through PR → API release → bykami-update.timer. Do not disturb other worktrees.

## Owner overrides / settled deviations from research defaults

- None beyond choosing the recommendations for decisions 1–6; architecture follows Opus target with `booking_mode` values `web`/`chat` (not `instant`), all 14 public prices already equal, 11 landing ids retired.
