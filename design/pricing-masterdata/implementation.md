# Pricing master data — Brief A implementation notes

Authority remains `requirements.md` > `decisions.md` > `pricing-masterdata-opus.md`.
Brief A ships the API, schema/seed, admin page and public API leak fix. Landing
catalog pull/build, booth changes and publishing/GitHub dispatch are Phase B and
are deliberately not part of this change.

## Schema (`0019_catalog_pricing.sql`)

- `catalog_groups`: flat slug-id group hierarchy (`parent_id`) with name, note
  (≤160) and order. Seeded roots/children: `self-photo` → `self-basic`,
  `self-motif`; `photobox` (note `Harga photobox berlaku per orang.`);
  `pas-foto`; `outdoor` → `outdoor-studio`, `outdoor-luar` (outdoor note).
- `catalog_packages`: brand-wide package copy, group, nullable
  `prints_included` (0–50), order. Canonical package ids are the 19 existing
  `booking_services` ids. The migration seeds this catalogue only when booking
  services already exist (an existing deployment); a fresh database gets it
  from `bykami booking seed`. An unexpected existing service row gets a fallback
  package mapped from its `service_line`, so `package_id` is never left NULL.
- `booking_services`: additive `package_id` (FK to `catalog_packages`) and
  `price_display` (`shown`/`quote`). Existing rows are backfilled; chat rows
  become `quote`. Rules are triggers (not `ADD COLUMN CHECK`s): non-null
  package, known display, non-negative price, shown price > 0, quote requires
  `booking_mode = 'chat'`. Quote + positive reference price is allowed.
- `catalog_changes`: append-only audit/history log; `MAX(id)` is the catalog
  revision. `baseline` rows are provenance and do not verify a price. A price is
  `verified` once a `price` or `confirm` row exists; quote rows always report
  `quote`.
- `bookings`: additive `price_idr`, `price_per_person`, `total_idr`; existing
  bookings are backfilled from their service. `Desk.Book` writes the snapshot
  in the same transaction, and a `BEFORE INSERT` trigger rejects a missing
  snapshot.

## Seed and copy

`bookingSeed` seeds catalog groups/packages only into an empty catalog and adds
missing baseline rows idempotently. Services are still `ON CONFLICT DO NOTHING`,
so production prices are never overwritten and admin edits survive restarts.
Landing copy wins where it exists: landing card copy for the Basic self-photo
packages, landing names/descriptions for Pas Foto, motif, photobox and
photographers, landing print counts (NULL where absent), Pas Foto formal 1–2
people / 15 minutes / per person, and the seed description for Fotografer
Studio. Photobox names are bare (`Y2K`, `Vintage`, `Maroon`, `LIGHTING`) with
the group heading/note supplying “Photobox”.

## API and admin

- All service reads join `catalog_packages`/`catalog_groups`; package
  name/description/group/order are read from the catalogue. `GET
  /v1/booking/services` adds `package_id`, `group_id`, `prints_included`,
  `price_display`, `price_status`, `price_label`, `groups[]` and `revision`.
  `price_idr` is omitted entirely for quote rows (internal reference prices
  never leave the server publicly).
- `/master-data` keeps the existing Background section and adds `#paket-harga`
  above it (anchor tabs `#paket-harga` / `#background`). Reads stay `staffOnly`;
  pricing mutations are `managerOnly` + CSRF. Staff see read-only cards and
  “Hanya manager yang bisa mengubah harga.”
- Manager edit form covers price (dots/spaces accepted), unit, name,
  description, prints, duration, headcount, order (up/down within group),
  active, and chat-only display + internal reference price. Price/unit/display
  changes first render a no-JS confirmation card (old → new, %, >50% / <Rp 5.000
  warning, new vs existing bookings text, hidden fields + CSRF); nothing is
  written until the confirmed POST. A separate “Konfirmasi harga” form writes a
  `confirm` row without changing the price. Every mutation checks the hidden
  `rev` against `MAX(catalog_changes.id)`, writes its audit row in the same
  transaction, and redirects to `#pkg-<id>`. History (last 5 rows) is shown in
  `<details>`. Slug, room, booking mode, buffer, group assignment/name/note, and
  creating/deleting packages remain locked.
- The confirmation copy includes the landing update ~3–5 minutes wording from
  FR-6, but the publishing pipeline/status UI itself is Phase B; no token or
  dispatch code is present here.

## Tests added/updated

- Migration test on a pre-0019 seeded DB (19 services + unexpected service +
  existing bookings + backdrops/calendar rows): 19 package links, fallback,
  snapshots, 20 baselines, triggers, repeat migrate no-op.
- Fresh DB migration leaves catalog empty for seed; seed test covers 19
  packages/8 groups, baselines, landing copy, quote mapping and edit survival.
- Booking snapshot + price-change audit/confirmation/verification tests and
  shape/snapshot trigger tests.
- Public API catalogue test and quote leak test (no `price_idr` key and none of
  350000/500000/850000/650000 in JSON).
- Admin pricing tests: manager vs staff permissions/CSRF, confirmation without
  save, confirmed save + audit + history, Konfirmasi harga, stale revision,
  validation, details/order/active, chat display/reference price, upcoming
  warnings.

## Phase B — studio landing and publishing

Local builds and PR verification use the committed revision 19 fixture at
`packages/content/src/catalog/studio.json`. Only the studio deploy job runs
`pnpm catalog:pull`. It requests the public catalog with the workflow run ID,
validates it and replaces the file atomically. A failed pull stops deployment.
The public API now includes an empty description when a manager clears that
field. No migration or booking logic change is needed.

Astro renders the active packages, notes and prices into HTML and writes the
same revision to `/catalog-version.txt`. The deploy job checks the built cards,
WhatsApp links, verified Offers and version before upload. Group IDs drive
layout independently of service lines. Outlet selection remains deferred until
rooms have outlet mappings. The offline booth keeps its own pricing.

The admin reads the website revision with a two-second timeout. Staff can
compare revisions. Managers can request a rebuild with **Terbitkan ulang**.
Successful pricing mutations request the same workflow after commit. A
dispatch failure leaves the saved change intact and shows a warning.

For immediate dispatch, set `BYKAMI_GITHUB_DISPATCH_TOKEN` in the API service
secret store with Actions write permission scoped to this repository.
`BYKAMI_GITHUB_REPOSITORY` defaults to `yudhabhaktin/bykami` and
`BYKAMI_STUDIO_URL` defaults to `https://studio.bykami.id`. The API requests
`deploy.yml` on main and waits up to five seconds for acceptance. The expected
3–5 minutes is an estimate for a direct rebuild.

**Release and PR note for Hermes.** Catalog sync runs every five minutes and
can also be started manually. It uses the workflow token with Actions write
permission. A valid API revision and a different or unreadable website revision
trigger Deploy sites on main unless a main deployment is pending. A failed or
invalid API read stops sync. Scheduling delays and build time can extend the
fallback beyond five minutes. Deploy sites can also be run manually on main.
After the API release, verify the revision in admin against the website, check
the scheduled workflow permissions and confirm a manager save reaches the
website. The API token is optional for fallback sync.
