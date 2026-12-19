# Delivery outbox and cloud media (Stage 6b-2)

Authority: `booth/docs/requirements.md` FR-UPLOAD 1–7, FR-API 3, FR-IMG 3,
FR-RETENTION 1–2; `booth/docs/plan.md` §3.4, §7.2 and Q10. Contract truth:
`api/README.md` §"Session galleries and WhatsApp" and the Go handlers
(`api/internal/httpapi/gallery.go`, `api/internal/booths/gallery.go`,
`api/internal/booths/delivery.go`).

## Outbox kinds and encoding

The existing `.NET`-only `outbox` table (`1003_outbox.sql`) is reused; there is
no new migration. `sent_at IS NOT NULL` means the row is finished, either sent
or stopped after a terminal failure. `last_error` distinguishes the two:

- success: `sent_at` set, `last_error` cleared;
- missing local file: `sent_at` set, `last_error = 'missing file'`;
- permanent rejection: `sent_at` set, `last_error = 'failed: <reason>'`.

Retryable failures keep `sent_at` null, increment `attempts`, set `next_at` and
store a reason without tokens, URLs, phones or response bodies (`HTTP <code>`,
`timeout`, `transport`, `invalid response`, `not enrolled`, `read error`).

Two kinds are used:

- `upload` — payload is one local JSON object:
  `{"session_id":"…","photo_id":"…","kind":"photo|clip","path":"derived/… or clips/…","content_type":"image/jpeg|image/gif","content_hash":"<original photos hash>"}`.
  `photo_id` is `photos.id` (opaque); `content_hash` lets the worker acknowledge
  `photos.uploaded_at`. `path` is relative to the data root and is kept as
  `$.path` because `Retention.Sweep` protects pending `upload` payload paths.
- `event` — payload is exactly one API event object
  `{"id","kind","at","session_id"?,"data"}`.

No `delivery` outbox kind is used: the optional WhatsApp request is sent
directly from the Delivery screen (`POST /v1/booth/deliveries`) and its
failures are shown inline without blocking Done.

## Enqueueing

On entering Delivery, when a non-dev session has an applied config snapshot
with `features.digital_delivery == true`, `SimFlow.EnqueueDeliveryUploads`
inserts:

- one `upload` per chosen photo whose `photos.derived_path` is present and
  matches the chosen path (the 2048 px EXIF-stripped JPEG derivative; originals
  are never queued);
- one `upload` per clip GIF belonging to those chosen photos when
  `clips.gif_path` is rendered and `features.clips == true`. The native App
  does not produce clips yet (no clip capture/render worker), so today this
  query finds none; when the clip pipeline lands its `clips.gif_path` rows are
  picked up without an outbox change.

Enqueueing is idempotent: a pending or already finished row with the same path,
or the same `kind + photo_id + content_hash`, is not inserted again. Enqueueing
is local SQLite only and never blocks painting Done. `--dev`, self-test and
unconfigured booths enqueue nothing and make no cloud calls.

## Worker and retries

`Bykami.Booth.Core.Cloud.OutboxWorker` is portable (fake HTTP/temp-files
tests). `BoothBridge` constructs it only in production, starts it with the
Supervisor/config loops, and gates flushing on an available credential
(`enabled: () => Credential is not null`), so an unenrolled booth is a no-op.
The loop runs every 5 s and is woken by `SignalOutbox()` after Delivery
enqueueing.

Uploads are processed in order (`created_at, rowid`): read the exact file
bytes, compute their SHA-256, create the gallery idempotently (session → gallery
cache in memory for the process lifetime; a 404/410 clears the cache), POST
`/uploads`, PUT to the returned signed URL **without** the booth bearer or
booth headers, then POST `/uploads/{id}/complete`. On success the photo is
acknowledged (`photos.uploaded_at`) and the outbox row is marked sent. The
acknowledgement is written before the outbox `sent_at` so a crash between the
two can only cause an idempotent retry, never an unprotected derivative.

Backoff follows `requirements.md` FR-UPLOAD 4 and plan §3.5 (overrides the
example cadence in the stage brief): full-jitter exponential backoff, base 1 s,
cap 5 min. After attempt `n`, `next_at = now + random(0, min(300, 2^(n-1)))`.

Terminal upload failures are never retried:

- missing file (`last_error = 'missing file'`, no HTTP call),
- invalid payload / path traversal / invalid size / content-type mismatch,
- HTTP 400, 409, 410 or 413 from any step of the upload chain.

HTTP 404/410 drop the cached gallery before classification; 401/403/404/426/
5xx, protocol errors, timeouts and transport errors retry with backoff.

## Events

`Store.EventsEnabled` is true only for production `SimFlow` instances
(`!dev`); dev, self-test and portable store fixtures default to off. Events
are emitted by the store at the state transition, so every failure path is
covered once:

| Event kind | Trigger | `data` |
|---|---|---|
| `print.done` | print job completes (`Store.Complete`) | `layout` (`4r`/`strip2x6`/`6x8`), `copies` |
| `print.failed` | print job fails (`Store.Fail`, recovery interrupt) | `layout`, `copies`, `reason` (sanitized identifier, e.g. `spooler`, `cancelled`, `paper_jam`, `interrupted`) |
| `session.closed` | paid session closes on Done (`Store.Close`) | `{}` |

`session.done` from the stage brief is sent as the API's accepted kind
`session.closed`: the server event allowlist (`booths/control.go`) accepts only
`session.started|paid|abandoned|closed`, `payment.*`, `print.*`, `media.*`,
`device.health`, `app.started`, `config.applied`, `update.*` and `error`, so a
`session.done` row would be permanently rejected with 400. For the same reason
`photo.uploaded` is not emitted, and payment events remain deferred with
payments. Data contains identifiers/numbers only — no phone, name, photo bytes
or free text.

Event rows are flushed after due uploads in batches of at most 100 events and
at most 256 KiB of serialized request body through `PostEventsAsync`
(`Idempotency-Key` derived from event ids). Every id in `accepted` or
`duplicates` marks its row sent; ids missing from both are retried with the
same backoff. HTTP 400/409/410/413 and oversized single events stop retrying
terminally; other failures back off.

## Retention and purge

While an `upload` row is unsent, `Retention.Sweep` keeps its `$.path` file and
also keeps `photos.derived_path` when `uploaded_at IS NULL`. A finished
(`sent_at` set) upload row no longer protects its path, including terminal
failures so rejected derivatives cannot pin disk forever; normal 7-day aging
then deletes derivatives and clip GIFs and marks `clips.purged_at`. Success
also sets `photos.uploaded_at`, so both protection clauses release together.
`RetentionTests` and `OutboxWorkerTests` cover the pending → sent transition.

## Delivery screen and WhatsApp

- Cloud/feature gate: `BoothBridge` exists only without `--dev`; the QR flow
  requires an enrolled credential, an applied config snapshot with
  `features.digital_delivery == true`, and a live session id. Otherwise the
  existing fallback copy is shown, no cloud call is made and Done works.
- On entering Delivery the screen enqueues uploads and starts
  `POST /v1/booth/galleries` asynchronously; the UI paints first with
  `Menyiapkan QR…`. On success it draws the returned `url` with QRCoder (same
  PNG helper as the Pay QR) and the Indonesian scan copy from
  `apps/kiosk/src/screens/Delivery.tsx`; on failure/offline it shows the
  existing "Booth ini belum bisa kirim file digital…" fallback. Done is never
  blocked by the gallery call or uploads.
- The WhatsApp form is enabled only in cloud mode with a gallery: phone
  keypad, required unticked consent checkbox, marketing checkbox kept visually
  (the API `POST /deliveries` body has no marketing field, so it is not sent),
  the under-18 note, and `Kirim` → `RequestDeliveryAsync(session_id, phone,
  consent_version)`. The customer's phone is passed through unchanged and is
  never logged; errors are mapped to clear Indonesian copy (503 =
  "Pengiriman WhatsApp belum aktif.", 400 = "Nomor WhatsApp tidak valid.",
  network = "Tidak ada koneksi. Coba lagi."). Success shows
  "Link dikirim lewat WhatsApp." and leaves Done available.
- `consent_version` is the applied config's `consent_version` when it is a
  real configured value, otherwise `kiosk-consent-2026-07` (the config parser's
  documented placeholder default `"1"` and an absent snapshot both resolve to
  the launch wording). Submitting can also create the gallery server-side.

## Secrets and diagnostics

Gallery tokens and presigned URLs are capabilities. They are never written to
logs, outbox rows, diagnostics or error text:

- `BoothGallery` and `BoothUploadCreated` override `ToString`; signed PUT
  errors drop the URL, response body and inner transport exception;
- the worker logs only row kind/reason/counts and stores only sanitized
  `last_error`;
- `DiagnosticsBundle.Redact` also masks `/g/<token>` gallery URLs, presigned
  URLs carrying signing query parameters, and `put_url`/`gallery_token`/
  `gallery_url`/`signed_url` key/value forms.

## Status counts

Existing `StatusData` fields are unchanged: `PendingUploads` counts unsent
`kind='upload'` rows, `PendingOutbox` counts unsent non-upload rows, and
terminal failures/missing files leave the pending counts once `sent_at` is
set.

## Remaining for Stage 6c and later

- Updater, launcher, installer, signed update flow and reboot (Stage 6c).
- Native clip capture/render pipeline (`clips`/`sheet_clips` GIFs) so clip
  uploads have rows to find; `features.clips` already gates the upload query.
- EDSDK camera driver and real camera clips (hardware stage).
- Contract test of galleries/uploads/deliveries/WhatsApp against a running API
  binary with R2/WuzAPI; server changes are out of scope here.
- Payment events (`session.paid`, `payment.settled`) once payments land; a
  server-side marketing-consent field if that checkbox should ever be sent.
