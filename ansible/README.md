# Ansible — what is inside the box

Terraform makes the box exist. This makes it usable. Nothing here creates a
cloud resource, and nothing in `infra/` shells out to a playbook.

```bash
ansible-galaxy collection install -r requirements.yml

export BYKAMI_VPS_HOST=<current public IP from the ECS console>

ansible-lint
ansible-playbook site.yml --tags base --check --diff
ansible-playbook site.yml --tags base
ansible-playbook site.yml --tags base            # re-run: expect changed=0
```

That last line is the real test. A playbook that reports changes on a second
identical run is not describing the box, it is editing it — and once that is
true you can no longer use a clean run to prove nothing has drifted.

## The host address is not in this repo

`inventory.yml` reads `BYKAMI_VPS_HOST` from the environment. The trial box's
public IP is pay-by-traffic and auto-assigned, so Alibaba releases it on stop
and hands back a different one on start; an address committed today is wrong
after the next stop. Unset, the connection fails with `Could not resolve
hostname BYKAMI_VPS_HOST-is-not-set`, which is the error naming its own fix.

## `base`

Swap, `vm.swappiness`, unattended upgrades, SSH hardening, deploy user.

Two things in it are less obvious than they look.

**`cloud-init` is held, deliberately.** The image ships Alibaba's build, which
owns the conffile pinning `datasource_list: [ AliYun ]`. Upgrading to the Ubuntu
archive build drops that file as an obsolete conffile, and a box that cannot
identify its datasource can come back from a reboot with no network config —
recoverable only through the VNC console. `unattended-upgrades` is enabled and
its allowed origins include plain `noble` and `noble-security`, both carrying a
newer `cloud-init`, so the hold is the only thing between those two facts. The
role asserts the hold rather than trusting the image to keep it.

**`authorized_key` runs with `exclusive: true`.** Rotating a key by adding the
new one leaves the old one authorized. That is not hypothetical here: a
disclosed key kept root on this box after it had supposedly been rotated,
because rotation only ever added. Declaring the full set means deleting a key
from `base_deploy_user_authorized_keys` deletes it from the box.

`base_permit_root_login` stays at `prohibit-password` until the deploy user's
key is proven. Setting it to `no` first locks the box, and the only way back in
is the VNC console.

## `cloudflared`

Install, service user, systemd unit, token. **No ingress config** — and that is
a deliberate departure from the one-line summary in `design/infrastructure.md`,
which lists ingress here.

The connector runs in remotely-managed mode: Terraform owns
`cloudflare_zero_trust_tunnel_cloudflared` and its routes, and the box holds
only a token. Ingress cannot live in two places. A `config.yml` here plus rules
in Terraform is two sources of truth, and the failure is a route that works
until the next playbook run restores a stale copy. Adding a hostname is
therefore a Terraform change, and this role should not need touching again once
the token is in place.

Two details in the unit are load-bearing:

- **The token is an environment variable, never an argument.** `cloudflared`
  reads `TUNNEL_TOKEN` for `--token`. Passed as an argument it would sit in
  `/proc/<pid>/cmdline`, readable by every local user via `ps`.
- **`--no-autoupdate`.** The self-updater replaces its own binary and restarts,
  which makes the running version something no playbook chose and no commit
  records. `apt` owns the version.

### Running it

The tunnel exists as of 2026-07-26 — `bykami.id` is registered and the
Terraform resources in `infra/cloudflare/tunnel.tf` are applied. The token
comes from that stack:

```bash
cd ../infra/cloudflare
install -m 600 /dev/null /tmp/tv.yml
printf 'cloudflared_token: "%s"\n' "$(terraform output -raw tunnel_token)" > /tmp/tv.yml
cd ../../ansible && ansible-playbook site.yml -e @/tmp/tv.yml
rm -f /tmp/tv.yml
```

A file rather than `-e cloudflared_token=...` on the command line, because an
argument is visible in `ps` to every local user for as long as the play runs —
the same reason the systemd unit passes it by `EnvironmentFile`.

### Verifying it, which is not what you would guess

`systemctl is-active cloudflared` and the tunnel's own `healthy` status both
report the connector's link to Cloudflare's edge. Neither says anything about
whether your origin answers. A box with nothing listening on `127.0.0.1:8080`
reports `healthy` and serves 502.

The only check that means anything is a request that reaches the origin and
comes back:

```bash
curl -s -o /dev/null -w '%{http_code}\n' https://app.bykami.id/healthz
```

The `app` role now exists and the box serves the API, so this returns **200**.
A 502 today means the service is down, not that nothing is deployed — check
`systemctl status bykami` before suspecting the tunnel.

## `app`

Binary drop, systemd unit with `GOMEMLIMIT`, SQLite data dir, backups.

```bash
./scripts/build-linux.sh                   # leaves dist/bykami-linux
cd ansible && ansible-playbook site.yml --tags app -e @booth.vars.yml
```

The role ships a binary and refuses to build one — a toolchain on a production
host is a liability regardless of how fast it compiles.

**`copy` compares checksums, which is what makes a redeploy safe.** An unchanged
binary fires no handler, so re-running the play does not restart the service and
does not drop in-flight requests. Only a genuinely new binary causes a restart.

**The health check is the deploy gate.** After the handlers are flushed — the
`meta: flush_handlers` is load-bearing, without it the check would test the
*previous* binary — the role polls `/healthz`, which touches the database. A 200
proves the app reached its own storage. `systemctl is-active` proves only that a
process started, which is the same trap as reading tunnel status.

### Pull-based deploy

CI publishes a GitHub Release tagged `api-<sha>`; the box polls and installs.
Nothing reaches into the box, which is the point — the VPS has one inbound rule
and GitHub's runner ranges are far too broad to allowlist without undoing the
reason the tunnel exists.

**On by default** (`app_update_enabled: true`) as of 2026-08-13 — a merge to
`main` reaches production on the box's own schedule, no redeploy step to
remember. Set it off per host to go back to pushing a binary by hand:

```bash
ansible-playbook site.yml --tags app -e app_update_enabled=false
```

The updater verifies a SHA-256 before anything touches the running system,
installs atomically with `mv`, restarts, then polls `/healthz` for 30 seconds.
On failure it restores the previous binary and leaves the version marker
pointing at the last release that passed — so the next run retries rather than
recording the bad release as installed.

All four paths were exercised against the real box on 2026-07-26: no release
(clean exit), good release (install + health pass), tampered binary (refused,
nothing changed), and a binary that never listens (installed, health failed,
rolled back, app healthy again after ~32s).

**The checksum proves integrity, not provenance.** Anyone who can push to
`main` can publish a release the box will install. That is the same trust
boundary as any CI deploy, and it is the reason the timer is opt-in. Signing
would close it and is not done.

**Do not sort releases by list order.** GitHub's list endpoint does not
reliably return newest-first — observed returning an older release ahead of a
newer one — so the script sorts on `published_at` explicitly. Taking the first
match installs a stale binary or appears to sit on the current version forever.

### Opening the operator console

The console signs in with a username and a generated password — not a phone
number, not a code from an app. See `api/README.md` for why it differs from the
customer flow.

**Enrolment is a shell job on the box**, because the console cannot enrol its
own first operator — that would need the login it does not have yet. A shell on
this box comes through the VNC console; it has no inbound SSH. The first
credential created on a fresh database is automatically a manager; one added to
a box that already has credentials is not, until a manager promotes it.

```bash
sudo -u bykami /usr/local/bin/bykami -db /var/lib/bykami/bykami.db admin password add kasir-1
```

That prints the password once, with a line saying it will never be shown again
and that anyone who reads it has full access. Sign in at `https://admin.bykami.id/`
with the label and the password. The password is the identity: the server looks
it up, finds whose it is, and attributes every write to that person.

`app_otp_delivery` has nothing to do with this and should stay empty. It gates
the *customer* auth routes, and the only sender that exists writes one-time codes
to the journal, where anything that can read the journal can read them. The
console used to be the reason people were tempted to set it; it is not any more.

**To take an operator's access away**, a manager disables them from the console's
`/operators` page, or from the shell:

```bash
sudo -u bykami /usr/local/bin/bykami -db /var/lib/bykami/bykami.db admin password rm kasir-1
```

That disables the credential; sessions belonging to it stop working on the next
request. The console and the API both refuse to remove or disable the last
manager, because somebody has to be able to get back in.

**If a manager forgets their password**, another manager resets it from the
console's `/operators` page. If every manager is locked out, the only way back
in is a shell on the box. This box has no inbound SSH — the tunnel is the only
path — so the recovery is the VNC console, which is why the deploy user exists
and why the binary is on disk. From there:

```bash
sudo -u bykami /usr/local/bin/bykami -db /var/lib/bykami/bykami.db admin password add emergency-1
sudo -u bykami /usr/local/bin/bykami -db /var/lib/bykami/bykami.db admin password manage emergency-1
```

Sign in as `emergency-1`, reset the forgotten manager from `/operators`, then
disable `emergency-1` and forget the password. The `manage` line is what makes it
a manager: `add` only does that on a database with no credentials at all, and
this box has some.

### Connecting the studio's Google Calendars

Booking works with none of this. Availability comes from its own database, and the
busy ranges it would read from Google are a cache — see `api/internal/booking`. So
this is what buys the owner's own calendar back, not what makes booking function.

Three steps, and only the third is in the console.

**1. A service account, and its key in the environment.** In Google Cloud: a
project, the Calendar API enabled, a service account, and a JSON key. Base64 it,
because the key is multi-line PEM and an `EnvironmentFile` has no syntax for a
value with newlines:

```bash
base64 -w0 < service-account.json      # macOS: base64 -i service-account.json
```

```yaml
# app.vars.yml
app_google_credentials: "ewogICJ0eXBlIjogInNlcnZpY2VfYWNjb3VudCIsCi…"
```

A service account rather than OAuth on purpose: an unverified Google project
issues refresh tokens that expire after seven days, so a consent-screen
integration works for a week and then stops silently. A service-account key does
not rotate. The cost is step 2.

**Optional shortcut for step 2 — use the console's “Hubungkan Google” button.**
Instead of sharing by hand, add an OAuth client of type *Web application* in the same
Google Cloud project, with the redirect URI exactly
`https://admin.bykami.id/settings/google/callback`. On the OAuth consent screen
(External, Testing is fine for the owner's own accounts) add the studio and booth
Google accounts as test users and include the scope
`https://www.googleapis.com/auth/calendar`. Then set both client credentials in
the deployment vars and apply them to the app:

```yaml
# app.vars.yml — keep the existing service-account credential and all other keys
app_google_oauth_client_id: "…apps.googleusercontent.com"
app_google_oauth_client_secret: "…"
```

With both the service-account key and the OAuth client configured, *Pengaturan*
enables **Hubungkan Google**. Sign in as the studio account, then press
**Buat & hubungkan semua ruangan** on the next screen: the console creates one
dedicated secondary calendar per room managed by that account (for example
“by KAMI — Photobox Y2K”), shares it with the service account as *Make changes
to events*, checks the service account can read and write it, and stores the
mapping. Finish, then repeat with the booth account for its rooms. Existing
rooms still mapped to a primary calendar show **perlu migrasi**; remapping them
moves upcoming app-created bookings to the new calendars and removes their old
app-owned events. New calendars start empty, so manual blocks and holidays have
to be added again there. A dropdown can still attach an existing owned secondary
calendar; primary calendars and calendars owned by another account are hidden.

The consent is online-only: the token is discarded when the session finishes.
Nothing refreshable is stored, so ongoing sync is still the service-account key
from step 1. If either credential is missing the button stays visible but
disabled, with a checklist saying which one is absent.

**2. Share each calendar with the service account.** In Google Calendar, per
calendar: settings → *Share with specific people* → add the service account's
address → permission **"Make changes to events"**. Nothing less lets it write a
booking in.

The address is printed on the console's **Pengaturan** page and logged at startup:

```bash
ssh <host> "journalctl -u bykami | grep service_account"
```

**3. Point each resource at its calendar id.** In the console, *Pengaturan* → paste
the Calendar ID next to each room → **Simpan** → **Tes sinkron sekarang**. The
Status column then shows what Google actually said, per room, so a calendar that
was not shared says `notFound` instead of failing quietly for a week.

The id is not the calendar's name. Find it in Google Calendar under settings →
*Integrate calendar* → **Calendar ID**; it looks like an address, often
`…@group.calendar.google.com`.

Same job from a shell, if the console is not open yet:

```bash
bykami -db /var/lib/bykami/bykami.db booking resources
bykami -db /var/lib/bykami/bykami.db booking calendar photobox <id>
```

Clearing a calendar id detaches it and drops the ranges it had cached, so a room
whose calendar is removed does not stay blocked against a calendar nobody reads.

**What is still shell-only:** opening hours, the Dzuhur and Maghrib breaks, the
packages and prices, and the backdrops each package offers, via
`bykami booking seed`. They change when the studio buys a room or a roll of
paper, which is rarer than connecting a calendar.

The seed is idempotent and has to be re-run after deploying a release that adds
to the catalogue — the backdrops arrived that way, and until it runs the
migration has left the tables empty, so the booking page asks nobody which
background they want and the console prints an em dash for every session.

### Backups are half-finished, deliberately visibly

A daily timer runs `sqlite3 .backup`, checks `PRAGMA integrity_check` and
deletes the copy if it fails, keeps 7, and writes `0600` under a `0750`
directory. `.backup` and not `cp`: the database is in WAL mode, so a file copy
can catch a checkpoint mid-flight and produce a backup that restores to a torn
state — and it usually looks fine, because the damage sits in pages the restore
does not touch until much later.

### Off-box copies to R2, and the storage cap

Enabled with a vars file — never `-e key=value`, which puts the secret in `ps`
for every local user:

```yaml
# r2vars.yml, mode 0600, gitignored
app_r2_enabled: true
app_backup_r2_endpoint: "https://<account>.r2.cloudflarestorage.com"
app_backup_r2_access_key_id: "..."
app_backup_r2_secret_access_key: "..."
```

```bash
ansible-playbook site.yml --tags app -e @r2vars.yml
```

**Two independent limits, because retention by count is not a bound.** Thirty
copies of a 72 KB database is 2 MB; thirty copies of a database that has grown
to 500 MB is 15 GB, and the first sign would be a bill. So there is also
`app_r2_budget_bytes`, default 2 GB against a 10 GB free tier, checked against
the bucket's actual contents before every upload.

Room is made **before** uploading, not after. Uploading first and pruning second
means the bucket transiently exceeds the cap, which is exactly the moment a free
tier stops being free.

Pruning targets `budget - size`, not `budget`. Targeting the cap itself leaves
no room for the upload, so the newest backup gets refused while older ones are
kept — backwards, since the newest is the one worth having. This was a real bug,
found by testing with a deliberately tiny cap; it looks correct until the bucket
is actually full, and then it silently keeps the wrong copies.

A backup larger than the entire cap is refused outright rather than pruned
around: deleting every previous copy still would not make it fit, so the old
ones stay.

**`no_head = true` in the rclone config is required, not tuning.** R2 returns
501 Not Implemented for the HEAD rclone issues to verify an object after upload.
The data lands anyway — rclone reports a failed copy, retries, and the second
attempt succeeds — so every backup logged two ERROR lines while working
perfectly. A nightly error that self-heals is worse than either outcome: it
trains you to ignore the log, and the first genuine failure looks identical.
Since that flag removes rclone's own verification, the script compares the
uploaded size against the local file itself.

**A failed upload never fails the backup.** Losing the off-box copy is bad;
losing the local one because the network blipped is worse.

Verified on 2026-07-26: the timer ran, the backup passed its integrity check,
and it opened with the real schema — `users`, `sessions`, `otp_challenges`,
`loyalty_entries`, `schema_migrations`. A backup nobody has opened is a
hypothesis.

## `attendance` — the outlet check-in PWA

The attendance module is part of the API binary (`api/internal/attendance`) and
answers on `absensi.bykami.id`. The tunnel ingress rule and DNS record are
Terraform resources in `infra/cloudflare/tunnel.tf`; apply that stack rather
than editing the connector's config by hand.

Configuration is written into `/etc/bykami.env` by this role and comes from
`roles/app/defaults/main.yml` under `app_attendance_*`. Pass real values in the
same vars file as the other app secrets (`-e @booth.vars.yml`):

- `app_attendance_google_client_id` / `app_attendance_google_client_secret` —
  Google Auth Platform → External → Web application. Leave JavaScript origins
  empty. Set `app_attendance_public_url` to `https://absensi.bykami.id` without
  a trailing slash. Register exactly
  `https://absensi.bykami.id/api/v1/auth/google/callback`. With only
  `openid email profile`, [Google Testing](https://support.google.com/cloud/answer/15549945?hl=en)
  does not restrict sign-in to test users. Check the email before approving staff.
- `app_attendance_admin_emails` — comma-separated Google addresses admitted as
  `ADMIN` on first sign-in (this is the bootstrap credential; there is no
  seeded password).
- `app_attendance_r2_endpoint`, `_r2_bucket`, `_r2_access_key_id`,
  `_r2_secret_access_key` — the private `bykami-attendance` bucket for photos.
  Use the account endpoint without a bucket path and credentials that can
  PUT, GET and DELETE objects there. Any missing value selects local disk.
- `app_attendance_webhook_url` / `_webhook_secret` — arrival notifications.
  With the URL empty, both `app_attendance_telegram_bot_token` and
  `app_attendance_telegram_chat_id` enable Telegram. With neither channel
  configured, check-ins succeed without creating outbox rows.
- `app_attendance_cleanup_utc` — daily photo purge, default `19:15` UTC
  (02:15 WIB).

Keep the bucket private with a 7-day lifecycle rule on `attendance/` in Cloudflare.

**On a pull-updated host with R2 backups**, set the existing `app_binary_src`
to `""` in `booth.vars.yml` to keep the installed release. Preserve all other
live app settings, including `app_r2_enabled: true` and the separate backup
bucket and credentials [above](#off-box-copies-to-r2-and-the-storage-cap).
The role rewrites the entire environment file and backup script. Omitting
the backup settings disables off-box uploads. Quote single-line YAML secrets
and avoid backslashes, leading quotes and surrounding whitespace in their
values because systemd parses the rendered assignments.

From the operator workstation with `BYKAMI_VPS_HOST` set to the current ECS
host and all settings in the same private vars file, run

```bash
cd ansible && ansible-playbook site.yml --tags app -e @booth.vars.yml
base=https://absensi.bykami.id/api/v1
curl -fsS "$base/health"               # status ok
curl -fsS "$base/auth/config"          # google_oauth true, dev_login false
curl -sS -o /dev/null -w '%{http_code}\n' "$base/auth/google/start"  # 302
```

The redirect alone cannot validate the client secret. Sign in as the
allowlisted admin, add an active **Outlet**, then have a staff member sign
in. In **Staf**, select their outlet and **Setujui & Aktifkan**. Have them
sign in again and check in on site during the shift window. Verify the
receipt and open the photo in **Kehadiran**.

## `booth` — a test deployment, and it should not outlive the test

Puts the **booth agent** on this box behind `booth-test.bykami.id`. The agent is
a booth binary: on a real deployment it owns a printer, a hot folder and a camera
on a PC in a shop, and it has none of those here. What it has here is a real
HTTPS origin, which is the one thing a laptop cannot provide — `getUserMedia`
refuses to run on an insecure origin, so the capture flow cannot be tried on a
phone without it.

Off unless `booth_enabled` is true. The role is listed in `site.yml`
unconditionally so that turning the flag back off **stops** the service rather
than leaving whatever was last deployed running indefinitely.

```bash
./scripts/build-linux.sh                   # kiosk bundle, then both binaries
openssl rand -hex 24                       # then put it in a vars file
cd ansible && ansible-playbook site.yml --tags booth -e @booth.vars.yml
```

`booth.vars.yml` is gitignored, so the binary path in it is the one thing about
this deploy that version control cannot keep honest. Point it at the script's
output and it stays true:

```yaml
booth_binary_src: "{{ playbook_dir }}/../dist/bykami-agent-linux"
```

A path under `/tmp` or a scratch directory works exactly once, then the
directory is cleaned and the play stops on a missing binary.

Two things this role refuses to do:

- **Put secrets in the unit file.** `/etc/systemd/system` is world-readable and
  `ExecStart` is visible in `ps`. The frame-sync token goes in a mode-0600
  `EnvironmentFile`.
- **Start the booth without a public host but no account.** The agent now uses
  a username+password login instead of a URL token. After this release,
  somebody must run `bykami-agent access add <name>` on the box before
  `booth-test` is usable again. The role does not create accounts — a password
  generated by Ansible and written to a vars file would be no better than the
  old token.

### Auto-deploy

`booth_update_enabled: true` puts the same release poller on the booth that
`app` has. CI publishes `agent-<sha>` with a linux/amd64 binary alongside the
Windows one; the box checks every ten minutes, verifies the checksum, installs,
restarts, and rolls back if `/api/state` does not come up.

Set it in the vars file **and clear `booth_binary_src`**. With both set, every
play run reinstalls the local build over whatever the timer pulled, which is a
deploy that silently goes backwards.

```yaml
booth_update_enabled: true
booth_binary_src: ""
```

This role's third refusal used to be pulling its own updates — *a temporary
surface should not acquire a supply chain*. What that argument was really
against was building a delivery mechanism nobody had asked for. Deploying by
hand turned out to mean deploying rarely, from a laptop, with the binary path
and the SSH firewall hole both going stale between runs; the supply chain was a
laptop either way, and a worse one.

The security property that mattered is untouched: **the box pulls, CI reaches
into nothing.** No inbound rule to open, no deploy credential in GitHub. What
the checksum does *not* buy is trust — anyone who can push to `main` can publish
a release, which is the same boundary as any CI deploy. Signing would close
that, and is not done here.

One difference from `app`, and the reason the script is not shared: the API is
a stateless request handler and can restart at any moment. The booth has a
customer standing in front of it who has already paid. So the updater **defers
while a session is live**, and treats a booth that will not answer `/api/state`
as busy rather than idle.

That wait is bounded at `booth_update_max_defer_minutes` (2h). Nothing sweeps
abandoned sessions — somebody who opens the QR screen and walks off leaves a row
in `awaiting_payment` forever — so an unbounded check would defer every release
from that moment on while still reporting success.

Watch it work:

```bash
systemctl list-timers bykami-agent-update.timer
journalctl -u bykami-agent-update -n 50
cat /var/lib/bykami-agent/.deployed-version
```

`GOMEMLIMIT` is 350MiB against the app's 1400MiB. The box is 2 GiB, the agent
decodes and rescales full-size frames, and without a limit of its own one 24 MP
frame at a bad moment takes the operator console down with it.

The matching Cloudflare ingress is `booth_test_enabled` in
`infra/cloudflare/`, also off by default. Both flags have to be on for the
hostname to resolve to anything.

## Order of operations, once the tunnel is real

1. `--tags base`, confirm a second run is `changed=0`
2. Install and start `cloudflared`
3. **Verify the tunnel actually carries traffic** — not that the service is
   `active`, which it will be regardless
4. Only then remove the port 22 ingress rule from the security group

Closing 22 before step 3 leaves a box reachable only through the VNC console.

### Booth API environment

Keep secrets in the owner's private local `booth.vars.yml` and pass it
with `-e @booth.vars.yml`. Encode each entire public PEM file as standard
base64 on one line. All booth settings below default to empty strings.

**Before upgrading with off-box backups enabled**, rename existing backup
variables from `app_r2_` to `app_backup_r2_` for `endpoint`, `bucket`,
`access_key_id` and `secret_access_key`. The backup bucket still defaults
to `bykami-backups`. Keep `app_r2_enabled`, retention and budget unchanged.
Use separate gallery credentials and a separate bucket for the API.

| Role variable | API environment | Purpose |
| --- | --- | --- |
| `app_booth_release_pubkey_b64` | `BOOTH_RELEASE_PUBKEY` | Release verification key |
| `app_booth_vendor_pubkey_b64` | `BOOTH_VENDOR_PUBKEY` | Vendor verification key |
| `app_booth_min_version` | `BOOTH_MIN_VERSION` | Minimum booth version |
| `app_booth_release_repo` | `BOOTH_RELEASE_REPO` | GitHub owner/repository |
| `app_wuzapi_url` | `WUZAPI_URL` | Private WhatsApp gateway |
| `app_wuzapi_token` | `WUZAPI_TOKEN` | Gateway user token |
| `app_r2_endpoint` | `R2_ENDPOINT` | Gallery storage endpoint |
| `app_r2_bucket` | `R2_BUCKET` | Private gallery bucket |
| `app_r2_access_key_id` | `R2_ACCESS_KEY_ID` | Gallery access key ID |
| `app_r2_secret_access_key` | `R2_SECRET_ACCESS_KEY` | Gallery secret key |
| `app_r2_region` | `R2_REGION` | Storage signing region |
| `app_gallery_base_url` | `GALLERY_BASE_URL` | Public gallery origin |
