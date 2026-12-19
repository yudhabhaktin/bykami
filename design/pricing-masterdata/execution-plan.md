# Pricing master data — execution plan

Authority: `pricing-masterdata-requirements.md` > `pricing-masterdata-decisions.md` > `pricing-masterdata-opus.md`.
Working tree: `/Users/ina/dev/bykami-landing-refresh`; branch `pricing-master-data` from `origin/main`.

## Stages and gates

1. **Baseline & safety**
   - Fetch `origin/main`; confirm clean tree and migration latest; check open PR conflicts (#108 migration 0016, #110 booth migrations).
   - Identify all consumers of `booking_services` (booking scan, sync, admin, CLI, API JSON, tests) and `studio.ts` (landing components, content schema, tests, booth drift test).
   - Gate: baseline tests/build pass; baseline note with exact commands.

2. **Migration + seed (API)**
   - Add forward-only migration for `catalog_groups`, `catalog_packages`, `catalog_changes`; additive `booking_services.package_id`/`price_display`; `bookings` price/total snapshot; baseline rows for 19 canonical packages/groups using landing copy; price_display quote for all chat services; snapshot existing bookings; triggers for offer shape and booking snapshot.
   - Seed creates catalog only into an empty catalog; existing admin edits survive restarts; `package_id`/`price_display` set for all seeds. Renumber migration to next free main number.
   - Gate: migration test on fresh DB + copy of prod schema with zero failing rows; 19/19 package links; all bookings get total_idr; `go test ./...` green.

3. **API + admin pricing**
   - Update booking service scans/joins so name/description come from packages; API JSON adds package/group/prints/price_display/price_status/price_label/groups/revision and omits reference prices for quote rows.
   - Book() snapshot price/per-person/total; existing booking tests adapted.
   - Admin `/master-data` “Paket & harga” section: grouped cards, manager-only forms (price/unit/name/description/prints/duration/headcount/order/active/chat display + reference price), confirmation card, catalog_changes log, revision conflict guard, history, status card/republish; backdrops remain.
   - Gate: unit/handler tests; browser check of master data at desktop/mobile, no scripts, 48px controls, save/confirm flow, CSRF; leak check API JSON has no quote reference prices.

4. **Landing catalog pipeline**
   - Add catalog pull script/build step from API (with `?build=` cache-bust), catalog fixture for tests/PR, map catalog to `Offering`/groups; remove studio price literals from `studio.ts`; update `Packages.astro` hardcoded grouping/per-unit hacks; remove duplicate FAQs; retire/rewrite booth drift test; update llms/jsonld/gaps.
   - Add deploy `catalog:pull` step failing closed; catalog version file; contract tests for live+fixture build; update tests.
   - Gate: `pnpm -r typecheck`, build, tests; fixture build renders same 18+studio package, all shown prices crawlable, no quote prices, landing copy matches decisions.

5. **Publishing hook + status**
   - Wire API-to-GitHub workflow dispatch securely if configured (env secret), admin status/re-publish handling; graceful UI when unconfigured (manual workflow + admin banner). Never log/print token.
   - Gate: test handler with fake dispatcher; status revision check; document secret setup requirement; if production secret cannot be provisioned in this run, record as open release gate with exact next step rather than faking success.

6. **Release & verification**
   - PR, CI checks, squash merge; API release via workflow; wait bykami-update.timer; verify production migrations, package/group rows, booking API leak closed, admin page markup/behavior; landing deploy pull/status; verify live landing/booking price alignment.
   - Record decisions/results in run dir; clean temp files/processes; report what is live and what remains (e.g. GitHub token setup) plainly.
