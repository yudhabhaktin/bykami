# api — the phase 2 monolith

One Go binary behind Cloudflare Tunnel, answering on two hostnames: the public
API at `app.bykami.id` and the operator console at `admin.bykami.id`. One
process and one port — `cmd/bykami/host.go` picks the surface from the Host
header, so a console page is not reachable at all on the address the booths
know. Identity, loyalty and booking are packages under `internal/`, not services
— `design/infrastructure.md` records why splitting them on 2 vCPU would buy
three GC heaps and no scaling.

| Package | Owns |
|---|---|
| `internal/store` | SQLite, pragmas, embedded migrations |
| `internal/phone` | Indonesian mobile numbers → E.164 |
| `internal/identity` | Phone-first accounts, OTP challenges, sessions |
| `internal/totp` | RFC 6238 codes and the `otpauth://` URI. Pure arithmetic |
| `internal/adminauth` | Operator credentials, Google bindings and live session grants |
| `internal/qr` | A QR symbol, drawn to a terminal or a PNG. No dependency |
| `internal/loyalty` | The append-only `#SobatKAMi` ledger |
| `internal/httpapi` | JSON transport. Parse, authenticate, delegate, encode |
| `internal/booking` | Availability, bookings, and the calendar sync loop |
| `internal/gcal` | Google Calendar, over `net/http` and no dependency |
| `internal/admin` | The operator console — server-rendered HTML, no JavaScript |
| `internal/admin` → `/settings` | Connecting the studio's Google Calendars, the one setup step that is not shell-only |

`cmd/bykami` splits the URL space, because it is the only place that knows both
handlers exist: the console takes `/`, the API takes `/healthz` and `/v1/`. Go's
ServeMux prefers the more specific pattern, so the console's catch-all does not
shadow the API — and an unknown path lands on the console rather than a bare
404, which is what a browser is most likely to hit.

`internal/httpapi` holds no business rule on purpose. A rule enforced in a
handler is a rule the next caller reaches around the moment it talks to the
database directly, so the invariants live with the data in the packages above
and this one only chooses status codes.

## The surface

Everything is JSON, and every response carries `Cache-Control: no-store` —
these are auth results and personal data, and Cloudflare sits in front.

| | | |
|---|---|---|
| `GET` | `/healthz` | Readiness. Touches the database |
| `POST` | `/v1/auth/code` | `{"phone"}` → 202. Mints and sends a one-time code |
| `POST` | `/v1/auth/session` | `{"phone","code"}` → `{"token","user"}` |
| `DELETE` | `/v1/auth/session` | Ends this session. Idempotent |
| `GET` | `/v1/me` | The authenticated user |
| `GET` | `/v1/me/loyalty` | `{"balance","entries"}` — balance is `SUM(points)` |
| `POST` | `/v1/membership/lookup` | `{"phone"}` → the member's card. No session, no code, no provider |
| `GET` | `/v1/booth/frames` | Booth sync: manifest of published, in-season frames |
| `GET` | `/v1/booth/frames/{id}` | The frame's PNG. `ETag`, so an unchanged poll is a 304 |
| `POST` | `/v1/booth/templates` | The booth reporting what it actually offers → `{"want":[sha256]}` |
| `PUT` | `/v1/booth/templates/art/{sha256}` | Artwork for a design the cloud has never seen → 204 |
| `GET` | `/v1/booking/services` | What is on sale. Public, `max-age=300` |
| `GET` | `/v1/booking/availability` | `?service=&from=&to=` → bookable start times, in WIB |
| `POST` | `/v1/booking` | Takes a booking → 201, or 409 if the slot went |
| `GET` | `/v1/booking/{id}` | One booking, for the confirmation page |
| `POST` | `/v1/booking/{id}/cancel` | `{"phone"}` — the number that booked it |

**Booking asks for no login, and is the only surface here that answers a
browser on another origin.** The pages it replaced asked for a name, a number and
an email; putting a session in front of a booking is the surest way to lose one,
and the OTP sender that would issue that session does not exist yet. The number
still becomes an account through `identity.EnsureUser`, so loyalty has something
to attach to later — what is skipped is proving possession of it, which the studio
already lives with because it phones people who do not turn up.

Because `studio.bykami.id` is a different origin from this one, those six routes
carry an `Access-Control-Allow-Origin` allowlist and an `OPTIONS` preflight. Never
a wildcard: two of them write. The `Content-Type: application/json` that `decode`
insists on is doing double duty — it is what makes the preflight happen, and it is
what keeps a cross-origin HTML form out of an endpoint that has no session to
check instead.

**Membership is reached by phone number, because that is the card's own key.**
`POST /v1/membership/lookup` takes the WhatsApp number written on the front of the
paper card and returns that member's card — nine slots, which gifts are waiting,
and when each may be handed over. It is public and it has to be: the point of the
change is that somebody can see their own stamps with no app, no login and no OTP
sender. What that costs is that a list of numbers can be walked through, so the
name comes back masked (`Isyara H.`), the number is echoed only because the caller
typed it, and the route is rate-limited per number *and* per address through rows
in `membership_lookups`. Nothing in that response can take a gift: redemption is
an operator action in the console, because a gift is a fulfilment somebody has to
hand over. `design/membership.md` records the trade and the design it rejected.

Native Windows booths enroll once per machine and use revocable bearer
tokens. The Go agent can still use `BYKAMI_BOOTH_TOKEN` for the four
frame and template routes. See [Native Windows booths](#native-windows-booths).

Authentication is `Authorization: Bearer <token>`, never a cookie. Two reasons,
and either alone would decide it:

- The first consumer is the **kiosk at `http://localhost`** on the booth PC. That
  is a different origin from `bykami.id`, so it could not send a platform cookie
  even if one were set — `platform-architecture.md` calls this out as
  "token-based or nothing".
- **`admin.bykami.id` is deliberately outside the `.bykami.id` cookie jar.** It is
  the operator-admin surface, and the jar has no opt-out: a `Domain=.bykami.id`
  cookie goes to *every* subdomain including `gallery.bykami.id`, which is the
  highest-risk surface on the platform.

Cookie-borne SSO across the vertical sites is still the plan. It becomes a
decision about which surface sets a cookie over these same tokens, taken per
surface — not a property of this API.

`idempotency_key` is never returned. For a payment-driven earn it is the
gateway's event id, and it is of no use to the customer whose entry it is.

## Auth is closed on the deployed box, and that is the point

`-otp-delivery` is empty by default, and with no delivery configured every auth
route answers **503**. `/healthz` keeps working, so the deploy's health gate and
the tunnel check are unaffected.

This is not a stub waiting to be filled in — it is two standing gates enforced
in code rather than remembered:

- **Residency.** `infrastructure.md` holds the trial box to synthetic sessions
  until the R2-versus-OSS fork is taken. Real logins would create real phone
  numbers on an offshore box.
- **Delivery.** The only sender that exists writes codes to the log, and a
  one-time code in a log file is a one-time code in whatever reads that log.

The gate runs *before* the service, so a request behind it writes no challenge
row — a row that would otherwise still be redeemable once the gate opened.

Sessions already issued are **not** revoked when delivery is switched off.
Changing a delivery setting is a strange way to log everybody out.

Opening it is therefore a deliberate act, and today it is a development one:

```bash
go run ./cmd/bykami -otp-delivery=log -db /tmp/bykami.db
```

The binary logs a warning at startup when that flag is set. The systemd unit in
`ansible/roles/app/templates/bykami.service.j2` does not pass it.

## Verify

```bash
go vet ./...
go test -race -count=1 ./...
```

`-race` because the ledger's guarantees *are* concurrency guarantees: the tests
that matter most spawn goroutines to prove a retried webhook credits once and
two redemptions cannot both spend the last points.

## Deploy

CI builds and publishes a release tagged `api-<sha>`; the box pulls it on a
timer. Nothing reaches into the VPS, because it has one inbound rule and
GitHub's runner ranges are far too broad to allowlist without undoing the reason
the tunnel exists. See `ansible/README.md`.

From a workstation, pushing rather than waiting for a pull:

```bash
./scripts/build-linux.sh                   # leaves dist/bykami-linux
cd ansible && ansible-playbook site.yml --tags app -e @booth.vars.yml
```

`copy` compares checksums, so redeploying an unchanged binary fires no handler
and does not restart the service. A second identical run reports `changed=0`,
which is what makes it safe to run whenever you are unsure.

## The operator console

`/` is the console, not an API route. Server-rendered HTML, no JavaScript, no
build step — the alternative is a second toolchain and a client-side session to
keep correct so that staff can look up a phone number.

| | |
|---|---|
| `GET /` | Login, or a redirect to the console when already signed in |
| `POST /login` | One password field, no username, no phone, no code |
| `GET /customers?phone=` | Balance and ledger history for one customer |
| `POST /customers/{id}/adjust` | Writes a compensating entry |
| `GET /frames` | What each booth is actually offering, then the catalogue below it |
| `POST /frames` | Upload a PNG. Everything else is read out of the file |
| `POST /frames/{id}/publish` | Put it on the booths, or take it off |
| `POST /frames/{id}/season` | Set or clear the date window |
| `POST /frames/{id}/delete` | Remove it |
| `GET /booth/art/{sha256}` | Artwork for a design a booth reported, addressed by hash |

**A frame is a PNG and nothing else is typed in.** The sheet size comes from its
dimensions and the photo cells from its transparent regions — flood-filled, then
filtered by size so a decorative cut-out does not become a slot a customer is
asked to fill with their face. A rectangle typed next to a picture that already
contains it is a chance to disagree with the picture, and the symptom is a face
printed off its slot, found on paper.

A hole does not have to be a rectangle. The photo fills the hole's bounding box
and the artwork, drawn over it, masks the photo back to whatever shape was cut,
so round and heart-shaped slots print correctly. What is rejected is a region
nowhere near its own bounding box — a border with a transparent middle, which
would otherwise be read as one slot the size of the sheet.

Uploads land **unpublished**. Detection is inference, and the check on inference
is a person looking at the slots drawn over the frame; publishing on upload
would put that check after the customer. The preview is checkered, so a hole
filled with white — the usual export mistake — reads as artwork rather than as a
hole.

### Stamps — the counter, replacing the pen

`/stamps` is where the paper card actually dies. An operator types a WhatsApp
number, sees that member's card and its slots, types the amount off the receipt
and confirms. An unknown number becomes a member on the same screen with a name
and nothing else — no OTP, no form, no app, because the phone in the customer's
hand is the account and the staff member is looking at it.

The rules are the card's, and they are the database's rather than a handler's:

- **One stamp per Rp 45.000, floored per transaction.** Rp 44.000 twice is zero
  stamps, not one. A below-threshold amount is refused with the shortfall and
  writes nothing, rather than recording a zero-point row.
- **Nine stamps fill a card.** A partial unique index allows one open card per
  member per program, which is what makes "which card does this stamp belong to"
  a question with one answer.
- **Gifts at 2, 4, 6, 8 and 9 are `membership_rewards` rows**, handed over by a
  conditional `UPDATE` whose row count is the result. Two staff members looking
  at the same phone cannot each spend the same gift, because the second write
  finds the row already taken instead of a balance to compare against.
- **A gift earned today is redeemed on a later visit.** `redeem_after` is the WIB
  date of issue plus a day, stored in the row, because that is the card's printed
  fine print rather than a screen's opinion.

A mistyped amount is voided, not edited: the void deletes the stamps and the
gifts they minted, writes a compensating entry to the ledger naming the operator,
and leaves the purchase row marked. It is the same split `0004_booking.sql`
documents for a cancelled booking — the slot rows are current state, the booking
row is the history — and it is refused if the gift was already handed over, since
that is the one thing a compensating entry cannot undo.

`bykami membership import -file cards.csv` brings the existing paper cards across
by name, number, stamps and barcode, idempotent on the barcode and safe to
re-run. It mints the gifts a card had already collected and marks them redeemed
immediately, because the customer already has them in their hand.

### The catalogue is also a subcommand

The console is the tool for this, and the catalogue is reachable from a shell
too, the same way `bykami-agent media` is. That began as a workaround for a
console nobody could sign in to; it survives the fix because a shell path is how
the box gets repaired when the console is the broken thing:

```bash
bykami -db /var/lib/bykami/bykami.db frames list
bykami -db … frames import strip-4.png "Klasik Empat" klasik
bykami -db … frames publish klasik-empat
bykami -db … frames season ramadan-2027 2027-02-08 2027-03-09
```

`import` prints the detected slots so they can be checked, and leaves the frame
unpublished — the same rule the console follows, for the same reason.

It was always preferable to switching the development OTP sender on to get a
login, which is what the alternative used to be: a one-time code in a log file
is a one-time code in whatever reads that log.

**A booth's frames are the built-ins *plus* whatever is published here.**
`agent/cmd/bykami-agent` appends the synced set onto `compose.Builtin()` rather
than choosing between them — a catalogue frame only displaces a built-in when it
carries the same id. So shipping a binary with new house frames does not
withdraw anything from the catalogue, and a request to "replace all the frames"
is two jobs: the release, and then

```bash
bykami -db … frames unpublish <id>     # booths drop it within five minutes
```

This is worth stating because it fails quietly in the direction of more. Nobody
notices the extra designs in a test — the booth still works, every frame still
prints — and the tell arrives as a customer picking artwork that was supposed to
be gone. Unpublish is the reversible half of the pair; `delete` is for artwork
that was wrong rather than artwork that is finished.

### Which is why `/frames` starts with the booths

The catalogue is what an operator uploaded. It has never been what a customer
sees, and the page used to show only the catalogue — so the built-in designs
every session picks from appeared nowhere in the console, and reading a booth's
real set meant `curl`ing its own `/api/state` over SSH.

So the booth says. `agent/internal/framesync` posts its live template set after
every poll and uploads the artwork for anything this side has never seen; the
console lists it above the catalogue, labelling each design *dari katalog* or
*bawaan aplikasi booth*, and marks a booth that has not reported for fifteen
minutes as out of date rather than current.

Three properties hold it in place:

- **It is hearsay, not authority.** Nothing read from a report decides what a
  booth is sent, which frames are live, or what a season means. A booth that
  lied would mislead somebody reading a page and could not publish itself a
  frame.
- **It is a cache, like the sync.** A failed report is logged and retried; it
  never blocks a session. The console going dark is not a reason for a booth in
  Jajag to stop selling.
- **Artwork is addressed by hash.** The same seven built-ins across a fleet are
  stored once, a design already in the catalogue is never uploaded back, and the
  poll after the first costs one small request.

It also makes "Tayang di booth" mean what it says. That label used to mean only
*published*, so a frame flipped on thirty seconds ago read exactly like one a
booth had been failing to download for a week; a published frame no booth has
now says **Terbit — belum sampai di booth**.

**Seasons are dates, not a switch somebody flips.** A Ramadan frame that has to
be turned off by hand is one that is still on the booth in August, and the
person who notices is a customer. The form asks for the last day it runs,
because that is how a person thinks about a season; the catalogue stores the
instant it stops.

Artwork is a `BLOB`. A full catalogue is single-digit megabytes — smaller than
the ledger will be within a year — and object storage would add a bucket, a
credential to rotate and a second thing that can be down while the database is
up. In the database the bytes share a backup and a transaction with the row
describing them, so a restore cannot produce a frame with no picture.

### Signing in

Password login works independently of Google. The operator label identifies
the person in console history. New passwords are generated, displayed once
and stored with a salted PBKDF2 verifier. Password sessions must rotate a
generated password at `/password/set`. Google sessions skip that step and
leave the password rotation requirement intact.

```bash
bykami -db … admin password add kasir-1
bykami -db … admin password list
bykami -db … admin password rm kasir-1
bykami -db … admin password manage kasir-1
bykami -db … admin password unmanage kasir-1
bykami -db … admin google preview
bykami -db … admin google invite kasir-2 operator@example.org
bykami -db … admin google email kasir-1 person@example.org
bykami -db … admin google email kasir-1 -
```

Bootstrap a password manager first. The first console credential gets a
permanent manager grant. Auto-provisioned Absensi rows never count toward
that grant or the last-manager guard. The list shows permanent and derived
grants, source, email and password availability. Preview lists active Absensi
admins and their existing links without exposing Google subjects.

Managers use **Operator** to add, reset, disable or change access. Confirm
with your own password or linked Google account, then submit the action
within 120 seconds. On the add confirmation, an email creates a Google-only
invitation. No mail is sent. An empty field generates a password instead.
A reset can enable a password on an invited console account. Changing or
clearing its email removes the Google binding, derived grant and Google
sessions. A password operator can connect or disconnect in **Akun saya**.

**Enabling Google grants every active Absensi ADMIN full console manager
access**, including prices, bookings and operators. Anyone able to promote
staff in Absensi can grant that access. Review the PWA, the attendance CLI
and `BYKAMI_ATTENDANCE_ADMIN_EMAILS`. An allowlisted address must first
become an active admin in Absensi. Console login never registers users.
Demotion or revocation takes effect on the next request. Linked console
operators retain their independent console rights. Console disable blocks
automatic re-entry. Only Absensi-sourced rows can be re-enabled. Both
admin interfaces remain available.

#### Enabling and rolling back Google sign-in

1. Rehearse migration 0021 on a private production copy. Check existing
   password access, sessions and foreign keys. Release with
   `BYKAMI_ADMIN_GOOGLE_REDIRECT_URL` unset. The button stays hidden,
   OAuth routes return 404 and Google sessions are refused.
2. Review `admin google preview` on the host. Demote unintended managers in
   Absensi first. Verify an independent password manager can sign in.
3. Publish the consent screen in Google Cloud (In production). Add
   `https://admin.bykami.id/auth/google/callback` as an authorized redirect
   URI on the existing attendance web client. Keep its Absensi redirect.
4. Set Ansible `app_admin_google_redirect_url` to that URI and restart with
   the updated environment. The server reuses
   `BYKAMI_ATTENDANCE_GOOGLE_CLIENT_ID` and
   `BYKAMI_ATTENDANCE_GOOGLE_CLIENT_SECRET`. Either missing disables login.
   Calendar consent has separate configuration and cookies.
5. Existing operators should sign in by password and link from **Akun saya**
   before their first Google login to preserve their label. Test the handoff
   on iOS Safari and Android Chrome and verify **Operator** shows Admin Absensi.

To switch off, clear the redirect setting and restart. This rejects Google
sessions while disabled. Before a binary downgrade, stop the service and run
`DELETE FROM admin_sessions WHERE method='google'` on the database. Older
binaries cannot enforce live Absensi checks. Leave the additive schema in place.

`-admin-phones` only supplies the default membership import attribution.

**This surface gets a cookie although the API does not.** A browser can send one
and an HTML form has nowhere to keep a bearer token without the JavaScript this
package exists to avoid. It is `__Host-` prefixed — a name browsers refuse
unless the cookie is `Secure`, has `Path=/`, and carries **no `Domain`** — which
turns the host-only rule from something this code must remember into something
the browser will not let it break.

State-changing forms carry a CSRF token derived from the session token itself,
so nothing has to be stored or expired beside it. A cross-site form cannot
compute it, because the cookie it derives from is `HttpOnly`, host-only and
`SameSite=Strict`.

Adjust is the only mutation, and it is the only one the ledger permits: history
is corrected by writing a compensating entry, never by editing a row. The
operator's label is recorded in the entry's reason, because the ledger has no
actor column and an anonymous adjustment cannot be defended later.

## Not here yet

- **The booth cannot earn.** Stamps are minted by an operator at the counter,
  which needs no credential that does not exist — the console is the earning
  surface today. A booth crediting its own sessions still needs one that is
  neither a customer session nor an operator's, and its captured number is
  exactly the unverified case `platform-architecture.md` refuses to credit.
  `design/kiosk.md` has the open question.
- **Nothing burns.** No route spends loyalty, because nothing spendable exists
  yet: the card's gifts are rows rather than points, and Dimsamcong sells nothing
  that redeems. The first real redemption is what will need a route and a rule.
- **A real OTP sender.** WhatsApp is intended and needs a provider account. It
  blocks *customer* logins and everything downstream of them. It no longer
  blocks the console, which is the one thing it used to block that had no
  business waiting on a provider — the console signs in with a password instead.
  See *Signing in* above.
- Photo uploads, the gallery, WhatsApp delivery and payment integrations
  remain outside the native control plane.

## Attendance PWA — `absensi.bykami.id`

`internal/attendance` is the outlet staff attendance module: Google sign-in, a
geofenced check-in with a mandatory live camera photo, permanent attendance
rows in the same `bykami.db`, and photos in a private Cloudflare R2 bucket
purged after 7 days. The React/Vite PWA in `apps/attendance` is built into
`internal/attendance/dist` and embedded in this binary.

- **Host split** — `cmd/bykami/host.go` sends the `absensi.bykami.id` name to
  the attendance handler, which serves the PWA and `/api/v1/*`.
- **Sign-in** — Go-native Google OAuth 2.0 / OIDC (authorization code + PKCE;
  ID token verified against Google's JWKS). No Firebase. New Google accounts
  land `PENDING` until an admin approves them; addresses listed in
  `BYKAMI_ATTENDANCE_ADMIN_EMAILS` become `ADMIN`/`ACTIVE` on first sign-in.
  `employee_code` is an admin-assigned profile field, not a login.
- **Sessions** — opaque token in a `__Host-bykami-attendance` cookie (HttpOnly,
  Secure, SameSite=Lax), DB-backed, 12 h for staff and 8 h for admins. Every
  mutating request needs `X-Requested-With`.
- **Check-in** — `POST /api/v1/attendance/check-in` multipart: `outlet_id`,
  `latitude`, `longitude`, `accuracy_meters`, `camera_facing`, optional
  `client_captured_at`, `photo` (≤ 512 KB). The server re-validates in the
  spec's order on its own clock: outlet + assignment, GPS, accuracy gate,
  Haversine radius gate, photo decode / re-encode (`image/jpeg`, max edge 1024,
  quality 75, strips EXIF), shift window, duplicate, then log + outbox in one
  transaction. `suspicious_flags` are informational only.
- **7-day retention** — `photo_expires_at = server_now + 7 days`, fixed for all
  outlets. The scheduler purges at 19:15 UTC (02:15 WIB); admins can trigger or
  dry-run it at `POST /api/v1/admin/cleanup/run`. The R2 bucket also carries a
  7-day lifecycle rule. Attendance rows are never deleted.
- **Notifications** — an outbox row is written in the check-in transaction and
  dispatched asynchronously (webhook when `BYKAMI_ATTENDANCE_WEBHOOK_URL` is
  set, Telegram otherwise), retried with backoff up to five attempts. Never
  includes the photo.
- **Routes** — `/api/v1/auth/google/start|callback`, `POST /api/v1/auth/logout`,
  `GET /api/v1/auth/me`, `GET /api/v1/staff/today`, `GET /api/v1/staff/history`,
  `POST /api/v1/attendance/check-in|check-out`,
  `GET /api/v1/attendance/{id}/photo`, and admin:
  `GET /api/v1/admin/dashboard/today`, `/api/v1/admin/attendance` (plus
  `/export`, `/{id}`, `/{id}/photo`), `/api/v1/admin/outlets` (PATCH accepts
  `is_active`), `/api/v1/admin/users` (plus `POST
  /api/v1/admin/users/{id}/revoke` — ends sessions, clears outlet assignments,
  sets DISABLED, keeps the attendance log — and `DELETE
  /api/v1/admin/users/{id}`, allowed only when the user has no attendance
  rows), `/api/v1/admin/cleanup/run|runs`, `/api/v1/admin/outbox`.
- **Admin screens & permissions** — registering/editing an outlet uses a
  MapLibre picker (OpenFreeMap vector tiles, draggable pin, place search via
  OSM Nominatim only on pressing Cari; no GPS capture) and every outlet row
  has a one-tap Aktifkan/Nonaktifkan button; new outlets always start active.
  Staff cards offer "Hapus akses" and, when there is no attendance history,
  "Hapus permanen". A "Pengaturan" page for staff and admin reports
  Location/Camera permission status, requests them and shows how to re-enable
  a denied permission. The CSP allows `tiles.openfreemap.org`,
  `nominatim.openstreetmap.org` and blob workers.
- **Multi-shift outlets** — each outlet owns its shifts
  (`attendance_shifts`: name, same-day `start_time`/`end_time`, grace 0–60,
  ISO-weekday `days` mask Mon=1…Sun=7, active), managed on the Outlet page
  (Outlet → Shift): add/edit/deactivate/delete. Staff are assigned per shift
  on the Staf card (`shift_ids`; outlet access follows assigned active
  shifts, `outlet_ids` is derived and the legacy outlet-assignment table is
  mirrored for rollback). Routes: `POST /api/v1/admin/outlets/{id}/shifts`,
  `PATCH /api/v1/admin/shifts/{id}`, `DELETE /api/v1/admin/shifts/{id}`.
  Deactivating or deleting the last active shift is `409 LAST_SHIFT`;
  deleting a shift with attendance history is `409 SHIFT_HAS_ATTENDANCE`.
  `attendance_logs` snapshots `shift_label`, `scheduled_shift_start`,
  `scheduled_shift_end` and `coverage_shift_ids`. Check-in accepts
  `shift_ids` (one shift, or every assigned shift running today = the
  "Semua shift" one-pair full-day combo; empty defaults only when one shift
  runs today): `NO_SHIFT_TODAY`, `SHIFT_REQUIRED`, `SHIFT_NOT_AVAILABLE`,
  `SHIFT_SELECTION_INVALID`. Window = outlet "Buka sebelum" before the
  earliest start until the earliest shift end; lateness vs earliest start +
  that shift's grace; one pair per staff/outlet/day and check-out inherits
  the check-in's coverage snapshot. Migration 0015 creates one "Shift 1" per
  existing outlet (end = start + old close-after, same-day clamp) and moves
  existing outlet assignments to it; legacy outlet columns stay mirrored.
- **Config** — all `BYKAMI_ATTENDANCE_*` variables live in `/etc/bykami.env`
  (see `ansible/roles/app/defaults/main.yml`). An empty Google client id/secret
  leaves sign-in at 503. `BYKAMI_ATTENDANCE_INSECURE_COOKIES=1` is for local
  HTTP development only.

### Local validation without a Google OAuth client

`BYKAMI_ATTENDANCE_DEV_LOGIN=1` turns on `POST /api/v1/auth/dev-login`
(`{"email": "..."}`, plus the usual `X-Requested-With` header) and makes the
login page offer an email box. It exists for local runs only, is off unless
that env var is set, and still goes through the same rules as Google sign-in
(the allowlisted admin email bootstraps ADMIN, pre-registered staff sign in as
STAFF, an unknown email stays PENDING and is refused). Never set it on the
deployed box.

```bash
export BYKAMI_ATTENDANCE_DEV_LOGIN=1 BYKAMI_ATTENDANCE_INSECURE_COOKIES=1
go run ./cmd/bykami -db /tmp/bykami-local.db
go run ./cmd/bykami -db /tmp/bykami-local.db attendance admin yudha.bhakti.n@gmail.com
go run ./cmd/bykami -db /tmp/bykami-local.db attendance seed
```

```bash
bykami -db /var/lib/bykami/bykami.db attendance admin yudha.bhakti.n@gmail.com
bykami -db /var/lib/bykami/bykami.db attendance seed   # 2 sample outlets, 3 sample staff
```

## Native Windows booths

Use **Booth** in the operator console. A manager creates an outlet under
`/outlets`, then a booth under `/booths`. Attendance and booths share
`outlets.id`. The attendance service creates a default shift, preserves
shift and geofence settings on edits, and stores codes in uppercase.
Booths receive the lowercase frame slug (2–32 letters, digits or dashes,
starting with a letter or digit). Rename any attendance code containing
underscores before assigning a booth. The attendance editor refuses an
underscore while an active booth uses that outlet. Use deactivation for
outlets with history. Deletion also removes the single remaining shift
and is blocked for assigned staff, multiple shifts, booth references
and attendance logs.

Managers enter their password and confirm enrollment, permanent revocation,
catalog publication and vendor uploads within 60 seconds. Confirmation is
bound to the session and action. The enrollment page displays one 8-character
code once. Generating a new one expires any outstanding code. Each code
expires in 60 minutes. A successful exchange rotates the booth token.
Only SHA-256 digests of codes and bearer tokens are stored. Revocation
invalidates outstanding codes and tokens. Use a new booth identity after
permanent revocation.

### HTTP contract

All paths below are relative to `/v1/booth`. Use JSON except for files.
Send `Authorization: Bearer <token>`, `Bykami-Booth-Version: 1.2.3`,
`Bykami-Booth-Component: app` or `supervisor`, a versioned `User-Agent`
and an `Idempotency-Key` on creation requests. Retries are keyed by the
event ID, command ID or single-use code. The header alone cannot replay
a token. Server timestamps are UTC. Check `server_time` in enrollment,
heartbeat, event and diagnostics results and `Bykami-Server-Time` for
versioned documents, binary downloads and conditional requests.

| Method and path | Behavior |
| --- | --- |
| `POST /enroll` | No bearer. Send `{"code":"ABCDEFGH","machine":{"name":"pc","windows_build":"26100","fingerprint":"opaque"}}`. Returns `booth_id`, `token` and `outlet`. Unknown, spent and expired codes return 410. |
| `POST /heartbeat` | Supervisor posts up to 1 MiB every 30 s with ±5 s jitter. Back off to 120 s after ten failures. See below. |
| `GET /config` | Fetch on a version change and every five minutes. Echo the quoted numeric ETag in `If-None-Match` for 304. |
| `GET /frames`, `GET /frames/{id}`, `POST /templates`, `PUT /templates/art/{sha256}` | Both bearer types work. Native reports inherit the assigned slug. Conflicting `outlet` returns 409. |
| `POST /events` | Send `{"events":[{"id":"opaque-id","kind":"print.done","at":"2026-12-19T04:00:00Z","session_id":"opaque","data":{"copies":1}}]}`. Result arrays `accepted` and `duplicates` contain IDs. Batch limit 256 KiB. |
| `POST /diagnostics` | Multipart fields `command_id` and file `bundle` (1 byte to 10 MiB). Requires a delivered, unexpired `collect_diagnostics` command for this booth. First upload wins. |
| `GET /releases/stable` | Public installer response, cacheable for 300 s. Returns 404 until stable is assigned. |
| `GET /vendor/{name}/{version}` | Authenticated private ZIP, described below. |

Leave `BOOTH_MIN_VERSION` unset during shared-token coexistence. When set
to a full SemVer without a leading v, older, missing or invalid versions
receive HTTP 426 with `{"error":"booth update required","code":"upgrade_required"}`
on data routes. Missing versions are logged as legacy. Enrollment, heartbeat,
stable and vendor downloads stay reachable. Unset `BYKAMI_BOOTH_TOKEN` at
cutover. Legacy requests then get 503 on the four sync routes. Enrolled
booths keep working.

The server saves the latest heartbeat, retains the last non-null inventory,
records state changes and tracks app and supervisor contact separately.
A heartbeat under 90 seconds old marks a booth online. A typical request is

```json
{
  "booth_time":"2026-12-19T04:00:00Z","uptime_s":600,
  "versions":{"app":"1.2.3","supervisor":"1.2.3","launcher":"1.0.0","vendor":{},"windows":"26100"},
  "app":{"state":"idle","session_id":null,"live_since":null,"last_status_at":"2026-12-19T04:00:00Z"},
  "update":{"state":"idle","target":null,"error":null},
  "config":{"applied_version":1,"pending_version":null},
  "devices":[{"role":"printer","driver":"spooler","health":"ok","local_override":true}],
  "media":{"sheets_remaining":312,"low":false},
  "queues":{"outbox":0,"uploads":0,"print":0},"disk_free_gb":120,
  "inventory_hash":"sha256:...","inventory":null,
  "acks":[{"id":"cmd_example","status":"done","detail":""}]
}
```

The response includes `server_time`, `heartbeat_interval_s`, `min_version`,
`booth` (id, name, placement, outlet), `config_version`, `release` (or null),
`vendor` (name, version, sha256) and `commands` (id, kind, args, expires_at).
Staff can queue `reload_config`, `resync_frames`, `doctor`,
`collect_diagnostics` and `restart_app`. Managers can also queue
`clear_cache`, `reboot` or set `args.force`. The client waits for idle
unless forced. Commands expire in one hour. Delivery marks each command in
the same transaction as the heartbeat. A lost response requires an operator
to queue a new command. The first acknowledgment wins.

Use opaque random event and session IDs. Never send PII, contact details,
pictures, access tokens or free-form customer text in telemetry or bundles.
Event kinds cover session started/paid/abandoned/closed, payment
created/settled/expired, print done/failed, media loaded/adjusted, device
health, app started, config applied, update actions and error. Use dotted
lowercase names. Event data accepts identifier strings for `layout`,
`reason`, `role`, `from`, `to`, `code`, `version`, `package_id`, `driver`,
`state`, `kind`, `channel` and numbers for `copies`, `sheets`,
`sheets_remaining`, `amount_idr`, `applied_version`, `duration_ms`, `delta`.
The allowlist cannot detect personal information disguised as an ID.

Staff can download diagnostics from booth detail. SQLite stores the bundle
as a BLOB. Startup and hourly cleanup delete bundles after 30 days and
events and state transitions after 13 calendar months, measured from
receipt. Downloads stop at 30 days. SQLite may reuse freed pages without
shrinking the file. Backups contain these bytes until their own expiry.

### Cloud configuration

Under `/booth-settings`, select global, outlet or booth. Each publication
creates an immutable snapshot for that scope. Top-level keys in the JSON
editor replace those keys in its previous snapshot. Omitted keys stay
unchanged. Use null at outlet or booth scope to remove an override.
Resolution recursively merges objects in global → outlet → booth order.
Arrays and scalar values replace inherited values. The master supplies
`outlet` and `placement`. Inactive outlets always resolve closed. The highest
applicable version is the ETag. Outlet edits and moves publish a new
snapshot so a move cannot rewind the version.

An example resolved document with the seeded defaults follows. Set a real
price before changing `open_override` from `closed` to `auto` or `open`.

```json
{
  "version":1,
  "outlet":{"id":"example","code":"example","name":"Example","address":"",
            "timezone":"Asia/Jakarta","latitude":0,"longitude":0,"active":true},
  "placement":"",
  "opening_hours":{"open":"10:00","close":"22:00"},
  "closed_dates":[],"open_override":"closed",
  "catalog":{"packages":[{"id":"standard","price_idr":0}]},
  "features":{"digital_delivery":false,"clips":true,"payment_mode":"cashier"},
  "consent_version":"1","retention_days":7,
  "texts":{"welcome":"Selamat datang"},"desired_drivers":{},
  "staff_pin_hash":"","technician_pin_hash":"",
  "update_window":{"start":"22:30","end":"09:30"},"heartbeat_interval_s":30
}
```

Staff may publish texts and scheduling fields (daily outlet-local HH:MM,
closed ISO dates and open override). Managers own the remaining fields.
Use string maps for texts and driver preferences, e.g.
`{"camera":"canon-edsdk","printer":"spooler"}`. Device-local technician
bindings take precedence. Empty PIN hashes disable the corresponding PIN.
Use `pbkdf2-sha256$iterations$salt_base64$hash_base64` with at least
600,000 iterations. The client applies new snapshots when idle and keeps
the previous snapshot offline. Payment mode is limited to cashier.

### Release and vendor signing

Set `BOOTH_RELEASE_PUBKEY` and the distinct `BOOTH_VENDOR_PUBKEY` to
P-256 SubjectPublicKeyInfo PEM blocks (`BEGIN PUBLIC KEY`), either raw or standard base64 of the
whole PEM file on one line. Only public
keys belong on the API. With a key missing, its ingestion path is disabled.
The release worker first contacts GitHub after ten minutes and repeats
every ten minutes. Managers can refresh at `/booth-releases`. It pages
through public releases from `BOOTH_RELEASE_REPO` (default
`yudhabhaktin/bykami`) anonymously. Drafts and unrelated tags are ignored.

For `booth-v<V>`, publish `bykami-booth-<V>.manifest.json`,
`bykami-booth-<V>.manifest.sig` and `bykami-booth-<V>-win-x64.zip`.
Sign SHA-256 of the UTF-8 prefix `bykami-booth-manifest-v1` followed by
one LF and the exact manifest bytes. Encode ECDSA P-256 as the 64-byte
IEEE P1363 r || s signature in standard base64. Raw 64-byte signatures
are also accepted. The API verifies type `release`, product `bykami-booth`,
tag version, `min_secure_version` no higher than version and one matching
ZIP entry in `files` with name, positive size and SHA-256 hex digest.
Clients verify the signed manifest and downloaded bytes again and enforce
the signed floor. The API serves `version`, `manifest_b64`, `signature_b64`,
`urls` and signed `urgent` (default false).

New releases are unassigned. A booth defaults to stable and an explicit
pin overrides its channel. Only one active booth may use pilot. For the
first install provision that pilot directly from the signed release.
Stable requires a manager to confirm 72 clean hours on the unpinned pilot
running that version. A heartbeat gap of 90 seconds, a down app, a version
mismatch or a reported update failure resets observation. The client
enforces the 22:30–09:30 outlet-local window. Urgent updates skip the
window but still wait for a live session to finish.

At `/booth-vendor`, confirm as a manager and upload multipart files
`manifest`, `signature` and `pack` (opaque ZIP up to 64 MiB). Use the vendor
key with the same signing prefix and signature encoding. The manifest
has this shape, with the lowercase SHA-256 of the exact pack bytes.

```json
{"type":"vendor-pack","product":"bykami-booth","name":"canon-edsdk","version":"13.21.10","sha256":"<64 hex digits>"}
```

The authenticated download wraps `manifest.json`, `manifest.sig` (base64)
and `pack.zip` in an outer ZIP. Verify the signature and digest before
loading. Vendor bytes stay in SQLite and out of public releases.

### Session galleries and WhatsApp

These JSON POSTs under `/v1/booth` require the enrolled booth bearer and
the usual version and component headers. Use opaque session and photo IDs
of 1–128 ASCII letters, digits, underscores, dots or dashes with no leading
dot. Never put customer details in IDs. Treat gallery tokens and signed
URLs as secrets, including in proxy logs.

1. Send `{"session_id":"s1"}` to `/galleries`. The result contains
   `gallery_id`, `token`, `url` and UTC `expires_at`. Show the returned URL
   in the delivery QR. Repeating the request preserves the original expiry.
2. POST the following to `/uploads`. A `gallery_token` can replace
   `session_id`. Use exactly one. The gallery must already exist.

   ```json
   {
     "session_id":"s1","photo_id":"p1","kind":"photo",
     "sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
     "bytes":123456,"content_type":"image/jpeg"
   }
   ```

   Send only chosen 2048 px EXIF-stripped JPEG derivatives or
   `clip` / `image/gif` animations, 1 byte through 16 MiB. Never upload
   originals. Hash the exact upload bytes. SQLite deduplicates by booth
   and SHA-256. A different gallery, length or kind for that hash gives
   409 to prevent overwriting another session. Retries return the same
   `upload_id` and a signed `put_url` with `expires_in` seconds (at most 300).
3. PUT raw bytes directly to that URL with matching `Content-Length` and
   `Content-Type`, without the booth bearer. POST `/uploads/{upload_id}/complete`
   after success. HEAD checks existence and length. A storage failure gives
   503 and a length mismatch gives 409. Retry completion safely until
   `state` is `complete`. The API trusts the client for image processing
   and the digest. HEAD cannot verify EXIF removal, dimensions or SHA-256.
4. For consenting customers POST
   `{"session_id":"s1","phone":"081234567890","consent_version":"kiosk-consent-2026-07"}`
   to `/deliveries`. This can precede uploads and creates the same gallery
   if needed. The booth attests consent by sending the version. Missing
   consent version or invalid mobile numbers give 400. The response contains
   `delivery_id`, `gallery_id` and `state`. Repeating with the same normalized
   number (62 prefix, digits only) returns the existing row in any state.

Set `GALLERY_BASE_URL` to the public origin (default
`https://gallery.bykami.id`). Route `/g/` on that host to the API and
disable caching. The same routes work on the API host. Anyone with the
link can view `GET /g/{token}`. The Indonesian HTML page can be empty while
uploads finish. Thumbnails and downloads use `GET /g/{token}/files/{upload_id}`.
The API streams only complete files from that gallery using internal
60-second signed GETs so visitors never see storage paths. Unknown links
and unrelated or pending files give 404. Expired galleries give 410.

#### Private R2 bucket and retention

Set `R2_ENDPOINT` to `https://<account>.r2.cloudflarestorage.com`,
`R2_BUCKET` to the private bucket name and `R2_ACCESS_KEY_ID` and
`R2_SECRET_ACCESS_KEY` to bucket-scoped read/write credentials on the API.
`R2_REGION` defaults to `auto`. The Go standard library signs path-style
S3 requests with SigV4. Missing storage configuration gives 503 on uploads,
completion and file access. Keep public bucket access disabled.

In Cloudflare R2 Object Storage, select the bucket, open **Settings**,
then **Object Lifecycle Rules** → **Add rule**. Name it `booth-30d`, set
prefix `booth/`, choose object deletion 30 days after creation, enable
and save. Check the enabled rule covers
`booth/<booth_id>/<session_id>/<sha256>.jpg` and `.gif`.
[Cloudflare lifecycle deletion](https://developers.cloudflare.com/r2/buckets/object-lifecycles/)
typically takes up to another 24 hours and can take longer.

Migration 0026 keeps `booth_galleries` and `booth_uploads` metadata for
idempotency and expired-link responses. Access stops on read 30 days
after gallery creation even if a file was uploaded later or still exists.
Startup and hourly cleanup remove expired galleries' `booth_deliveries`
rows, including phone and consent. Backup copies follow backup retention.

#### Sender and remaining Windows work

Set `WUZAPI_URL` to the private gateway base URL and `WUZAPI_TOKEN` to
the dedicated number's user token on the API only. Both empty leaves the
sender unconfigured (S0): booth deliveries give 503 without queuing. Only
one set, or a malformed URL/token, fails startup instead of silently
disabling the sender. GET calls have a 5-second timeout, connect 15
seconds and other POSTs 10 seconds. Redirects are never followed.

The worker polls every two seconds, checks the sender before sending,
and sends at most one message per tick (about 30 per minute) so a held
backlog cannot burst from a freshly linked number. `connected && loggedIn`
is the only deliverable state. While the gateway is unreachable,
unlinked, pairing, or disconnected (connected=false), queued rows stay
`queued` with `last_error='sender offline'` and keep `attempts` unchanged,
retrying about once a minute until the gallery expires. A message-specific
failure while the sender is healthy still spends an attempt: retries
after 15, 30 and 60 seconds, then `failed` on attempt four. Each request
has the timeout above; a one-minute lease allows crash recovery. A
timeout or crash after gateway acceptance can produce a duplicate
message. Logs mask phones and omit upstream bodies, tokens and URLs.
Expired links are skipped.

Runbook:

1. **Configure.** Provision WuzAPI and its user (separate deploy role),
   then set Ansible `app_wuzapi_url` and `app_wuzapi_token`. Run the app
   role. `journalctl -u bykami` must not report `invalid WUZAPI_URL or
   WUZAPI_TOKEN`; `/whatsapp` shows "WhatsApp belum tertaut".
2. **Link.** Click "Tautkan WhatsApp", enter your password, confirm, and
   scan the QR on `/whatsapp/pair` with the dedicated studio phone. The
   overview should show the right `+62…` number.
3. **Verify.** Send a test message to your own phone. It uses the saved
   template and `/g/contoh`; a 2xx from WuzAPI is acceptance, not a
   delivery receipt. The console allows one test per 30 seconds and 20
   per rolling 24 hours.
4. **Pilot.** In `/booth-settings`, set `features.digital_delivery: true`
   for one booth, run a real session, and check the link opens. Widen to
   the outlet, then globally. Queue counts are on `/whatsapp`.
5. **Rotate the number.** "Putuskan tautan" removes the linked device
   from the phone; queue rows wait while unlinked. Link the new phone
   and send a test message.
6. **Rotate the token.** Create or update the WuzAPI user with a new
   token, update Ansible vars, run the app role, and re-pair if needed.
7. **Gateway down.** Restart WuzAPI. If the session resumes without a
   scan, the held queue drains at most one message per tick. If not,
   reconnect from `/whatsapp`.
8. **Phone lost.** Remove the linked device from WhatsApp on a new phone
   or use "Putuskan tautan", then pair the new phone.

`whatsapp_templates` (migration 0027) is append-only in the backed-up
SQLite database; no seed row exists, so a fresh install and a rollback
send the original code default. Restoring an older database rolls the
template back; check the version line on `/whatsapp` afterwards. Do not
back up WuzAPI's session store: it holds linked-device keys and is cheap
to recreate by scanning again. Treat gallery tokens as secrets.

Stage 4c/6 still needs the Windows derivative and GIF pipeline, delivery
QR, two initially unticked consent boxes, and the SQLite outbox. Use
`kiosk-consent-2026-07` until the wording changes. Configure that version
before enabling delivery. Queue work at session end without blocking Done,
retry with full jitter (1 second base, 5 minute cap), and defer local
purge of uploadable files until completion is acknowledged.

### Booth console

On `admin.bykami.id`, managers use `GET /whatsapp` for session health,
queue counts and gallery messages. The overview is static: it never
auto-refreshes. Pairing uses `GET /whatsapp/pair`, the only page that
sends a `Refresh` header (4 s) while a 5-minute pairing window is active
and not terminal; only the manager session that confirmed the password
sees the QR. `GET /whatsapp/status` is gone. All responses use no-store,
nosniff and the console CSP; `img-src data:` is widened only on the pair
view when a validated raster QR is present.

`POST /whatsapp/{connect,logout,template,test}` requires manager access
and CSRF. Connect (except up to three restarts inside the owning session's
window), logout and template changes also require password confirmation
through a single-use 60-second token bound to session, path, scope and
body; password attempts share the console lockout. Template saves are
normalised (CRLF/CR to LF, trimmed) before confirmation and validation:
exactly one `{link}`, no other braces, no `://` or `www.` outside
`{link}`, no control characters except newline/tab, no bidi controls,
valid UTF-8, at most 1000 runes. Invalid drafts re-render with 422 and
the draft kept; preview needs no password; the confirm card shows the
rendered preview. Versions are append-only with author and time; reset
inserts the byte-identical code default as a new version. Missing or
invalid stored versions fall back to the default with a warning log.
Sends render the newest valid version at send time and substitute the
gallery URL. Test sends use the saved message with `/g/contoh` on the
gallery origin and respect the 1/30 s and 20/24 h limits.

Staff can open `GET /booth-install`. `GET /booth-install/asset/{name}`
redirects only the assigned stable version's Windows ZIP, manifest,
signature and installer ZIP to GitHub. Publish the additional
`bykami-booth-<V>-installer.zip` alongside the signed release files.
The poller does not check for this optional asset. Managers can submit
`POST /booth-install/code` with CSRF and password confirmation to get
a PowerShell command containing a single-use code valid for one hour.
