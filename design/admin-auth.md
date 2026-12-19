# Admin access and operator identity

The console at `admin.bykami.id` attributes writes to an operator label.
Password login remains available. The [Google amendment](#google-sign-in-and-absensi-admins)
extends the password design below with verified Google identities and live
Absensi grants.

## One password per person, not one shared password

The form is identical either way, so this is not a question about the UI. It is
about what is behind it.

Give each operator their own generated password and the pair — label plus
password — is the identity: the server looks it up, finds whose it is, and
attributes the write to that person. Share one password and two properties die
at once:

- **Attribution.** `membership_purchases.operator` is `NOT NULL` and its comment
  says why — "Which human wrote the stamp. Provenance at the counter is a
  person." With one shared secret, that column records the fact that somebody
  logged in, which is the one thing never in doubt. The row a dispute needs is
  the row that stops meaning anything. Correcting it later is impossible: the
  question is unanswerable rather than unanswered.
- **Revocation.** Disabling one credential ends that person's access on their
  next request and nobody else notices. With a shared password, the only lever
  is rotation, which logs out everybody — including whoever was going to
  investigate. The usual result is that nobody rotates.

With one operator, per-person and shared are the same thing in practice: one
password exists, one person has it. The difference appears on the day there is a
second.

## Managers and the last-manager guard

Managers have a permanent console grant (`can_manage` from migration
0012), an active linked Absensi ADMIN grant, or both.

- **`UnsetManage` refuses to remove the last manager.** Somebody has to be able
to get back in.
- **`RemoveWithActor` refuses to disable the last manager.** A console with no
manager is a console nobody can administer, and the only fix would be a shell on
the box — which this box does not have.
- **The first console credential is automatically a manager.** The insert
  counts only console rows. The guard and the write run in one transaction
  and only enabled permanent console managers count.

Migration `0013_admin_manager.sql` repairs installs that `0012` left managerless:
when no non-disabled credential has `can_manage = 1`, it promotes the
earliest-created one. It is a no-op on an empty table and on a table that
already has a manager.

Every operator-management action requires fresh confirmation from a manager.
The interstitial accepts the manager’s own password or linked Google account.
The same holds for fleet confirmations (booth, WhatsApp, catalog, vendor):
a Google-only manager presses "Konfirmasi dengan Google" and the OAuth round
trip returns to a GET confirm page whose CSRF-protected POST runs the action.
The resulting single-use grant binds the session, action and target label for
120 seconds. Only the CSRF-protected confirmation POST changes anything.

## Password rotation

Password credentials start with `must_change=1`. This redirects password
sessions to `/password/set` until the operator changes the password.

The reason is attribution, which is the whole reason the username exists. A
generated password is known to whoever generated it, so if it stayed the working
password the manager could sign in as the cashier — and every write that cashier
made would be deniable, with the row naming a human meaning very little. Rotating
at first use kills the handed-over password before it can serve as an alibi, and
`created_by` records that the handover happened anyway.

The new password is the operator's own, so the server asks for twelve characters
and nothing more. Length is the only rule that does measurable work; symbol
requirements mostly produce `Password1!` and a note on the monitor.

**Reset is the manager's job, and it stays in the console.** `/operators` has a
Reset action that issues a fresh one-time password, shows it once, and sets
`must_change` again — the same path as creating somebody, needing nobody outside
this system. Email was considered and rejected: there is no mail sender here at
all, and a reset link would make the
mailbox the way into an admin console, which is a weaker lock than the password
it protects. When a WhatsApp provider eventually exists for customer OTP, the
same sender can carry a short-lived code. Until then the manager standing next to
the person is the recovery path — and if the manager forgets their own password,
the shell on the box is the way back in, which is exactly why that bootstrap
stays.

## What is given up, stated plainly

**Two factors became one, and one factor is honestly one.** A password that
leaks, that is shoulder-surfed at the counter, or that is reused from somewhere
else is total access to every customer's phone number, every card, every
booking, and the ability to void a purchase. That is a real downgrade from
TOTP, taken deliberately in exchange for not having to enrol an authenticator
before a person can work.

Everything below exists to make one factor as strong as one factor can be.

## How the login works

```
admin_credentials
  id           TEXT PRIMARY KEY
  label        TEXT NOT NULL UNIQUE      -- "yudha", "kasir-1"
  lookup       BLOB NOT NULL UNIQUE      -- SHA-256 of the password
  hash         BLOB NOT NULL             -- salted PBKDF2-HMAC-SHA256
  salt         BLOB NOT NULL
  can_manage   INTEGER NOT NULL DEFAULT 0
  created_at   INTEGER NOT NULL
  last_used_at INTEGER
  disabled_at  INTEGER
  created_by   TEXT
  disabled_by  TEXT
```

`lookup` is the index, because a KDF cannot be searched. `hash` is what is
verified. **Both are checked**, and that ordering is the point: a lookup that
merely found a row would make a database read a login, because the reader could
add their own row and sign in. Verifying the KDF afterwards means the index is
useful for finding a candidate and useless as a credential.

The password is generated, not chosen: 24 characters of base32-ish alphabet from
`crypto/rand`, which is ~120 bits. That is why a fast hash is acceptable as the
index and why the KDF's iteration count is insurance rather than the main
defence — there is no dictionary to attack.

Hashing is `crypto/pbkdf2` with HMAC-SHA-256 from the standard library. No new
dependency: the repository's dependency list is deliberately tiny, and the
alternative (`golang.org/x/crypto`) would be a module added for one call.

## Google sign-in and Absensi admins

Migration 0021 preserves existing credentials and sessions as password
credentials and sessions. Google-only rows use random placeholders in the
legacy required fields. Password verification also checks `password_enabled`.

Managers may invite a Google email from Operator or use the CLI. The first
verified login binds its subject. A known subject wins over an email change.
A different subject cannot claim an already bound address. A label alone
never identifies a Google account. Linking from Akun saya preserves a password
operator’s label. Unlink requires a password-enabled credential and clears
the email, subject, attendance link and Google sessions.

Absensi resolves the verified subject first and can bind a registered email
once with an audit entry. It never registers anyone through the console.
Active ADMINs receive full manager access. Their first Google login links a
matching console credential or provisions an Absensi credential labelled with
the email and a short ID suffix on collision. Its permanent manager bit stays
zero and it cannot receive a password. A disabled credential blocks automatic
provisioning. Re-enabling is limited to Absensi rows. A deliberate new console
invitation can grant separate access without inheriting a disabled link.

A single join checks the session, credential and current attendance role and
status. Absensi-only access ends on demotion, suspension or deletion. A linked
console operator falls back to permanent console grants. Only permanent
console managers count toward the last-manager guard. Attendance attribution
uses the linked user ID when present and otherwise `admin:` plus the label.
Anyone who can promote an Absensi ADMIN can grant full console management.

The attendance OAuth client verifies ID tokens and uses PKCE. The ten-minute
state cookie is Secure, HttpOnly, host-only, Lax and scoped to `/auth/google`.
The callback consumes in-memory state once. For linking and confirmation it
rechecks the original session by digest. A same-site handoff link resumes the
30-day Strict session without JavaScript. Disabling the redirect rejects Google
sessions. See [Signing in](../api/README.md#signing-in) for rollout and rollback.

## The console stops borrowing a customer session

Today signing in to the console calls `identity.StartSession`, which mints a row
in `users` for the operator's phone number. That is why the comment in
`identity.go` says "an operator who has never been a customer has no users row
until the first time they sign in to the console". With no phone there is no
such row to mint, and the borrowing stops:

```
admin_sessions
  token_hash BLOB PRIMARY KEY
  credential_id TEXT NOT NULL REFERENCES admin_credentials (id)
  expires_at INTEGER NOT NULL
  created_at INTEGER NOT NULL
```

Thirty days, unchanged, and the cookie keeps its `__Host-` shape: `Secure`,
`Path=/`, no `Domain`, `HttpOnly`, `SameSite=Strict`. One paste per device per
month. A console session is now a console session and nothing else.

## Why not a JWT

A JWT is self-contained, which is precisely the problem: it cannot be revoked
before it expires, so `password rm kasir-1` would keep working until their token
ran out, and a stolen one is valid for its full lifetime. It also moves identity
*into* the token, where the client holds it, instead of deriving it per request —
the property `admin.go` was built around ("privilege is derived per request and
never stored in the session"). The opaque token in `admin_sessions` is what makes
revocation instant, and there is nothing to gain by replacing it.

## Shared login lockout

Password and Google sign-in use the same per-address attempt history.
Eleven recorded attempts in fifteen minutes trigger the lockout. Unknown,
disabled and Google-only labels still take the dummy password KDF path.
Google refusals use one public message and log a reason code only.

## What is removed

- **The authenticator login path**, and with it `bykami admin enroll` and
  `bykami admin revoke`. `internal/mfa` and the `admin_totp` table from
  migration `0005` stay in the tree rather than being deleted in the same change:
  migration `0005` may already have run on the box, and a schema that removes a
  table is a schema that cannot be rolled back. Unused is recoverable; dropped is
  not.
- **`-admin-phones` stops being an authentication input.** It keeps one job: the
  operator attributed by `bykami membership import` when no label is given. That
  flag should eventually become `-operator <label>`, and that is a follow-up, not
  part of this.

## Reversal

The TOTP registry is left in place and the console's login is one handler, so
restoring the authenticator is putting a second step back in front of a session
that already exists. Nothing here forecloses it, and if the owner later wants two
factors, the shape to reach for is per-credential, not a global switch.

## What the change is judged by

Not by whether it is easier to log in — it obviously is. By whether **a write in
the ledger still names a person**. If `membership_purchases.operator` starts
carrying a label that three people share, the change failed on its own terms,
whatever the login screen looks like.
