# Booth control pipe protocol (Stage 6a-1 addition)

Authority: `booth/docs/plan.md` §3.3 and `booth/docs/requirements.md` FR-PROC 3.
The portable codec is `Bykami.Booth.Core.Protocol.PipeMessageCodec`.
This note records the concrete nested shapes and the `enroll_result` addition.

## Framing

- Named pipe `bykami-booth`, UTF-8, one JSON object per line, compact JSON.
- Every message carries `"t"` as its discriminator. Serialize with
  `PipeMessageCodec.Serialize(message)` and append `\n` (or use
  `SerializeLine`). `Parse`/`TryParse` accept a line with or without its line
  ending, reject blank lines, unknown `t`, invalid JSON, wrong value types,
  invalid enum values, missing required fields and semantically invalid
  payloads without throwing. Unknown extra properties are ignored.
- Timestamps are RFC 3339 UTC (`Z`). Enums serialize lowercase
  (`snake_case` for multi-word values).
- Optional properties are omitted when null. `update_status.target` is always
  present and may be null.

## Messages

| Direction | `t` | Shape |
|---|---|---|
| App→Sup | `hello` | `{"t":"hello","version":"1.4.27","pid":4242}` |
| App→Sup | `status` | `{"t":"status","state":"idle\|session\|printing\|maintenance\|closed","session_id"?: "...","live_since"?: "2027-01-10T08:00:00Z","devices":[{"role":"camera","driver":"canon-edsdk","model"?: "...","health":"ok","code"?: null,"local_override"?: false}],"media":{"sheets_remaining":312,"low":false},"outbox":{"outbox":0,"uploads":3,"print":0},"config_version":43,"inventory_hash"?: "sha256:…","inventory"?: [...]}` |
| App→Sup | `ack` | `{"t":"ack","id":"cmd_…","status":"done\|failed\|rejected","detail":"..."}` |
| App→Sup | `enroll` | `{"t":"enroll","code":"ABCDEFGH"}` |
| Sup→App | `command` | `{"t":"command","id":"cmd_…","kind":"reload_config\|…","args":{}}` (`args` must be a JSON object) |
| Sup→App | `config_available` | `{"t":"config_available","version":43}` |
| Sup→App | `update_status` | `{"t":"update_status","state":"downloading","target":"1.4.28"}` (`state` is `idle\|available\|downloading\|verifying\|awaiting_idle\|swapping\|committed\|rolled_back`; `target` may be null, key always present) |
| Sup→App | `exit` | `{"t":"exit","reason":"update\|restart"}` |
| Sup→App | `enroll_result` | `{"t":"enroll_result","ok":true,"booth_id":"bth_…","outlet":{…}}` or `{"t":"enroll_result","ok":false,"error":"..."}` |

### Enroll result addition to plan §3.3

Plan §3.3 has App→Sup `enroll {code}` but no reply. The Supervisor owns the
cloud token and enrollment call, so it returns one `enroll_result` to the App:

- `ok` (required boolean).
- `booth_id` (string, present when `ok` is true).
- `outlet` (object, optional): the API's full `outlet` object as returned by
  `POST /v1/booth/enroll` (`id`, `code`, `timezone`, `name`, `address`,
  `latitude`, `longitude`, `active`), so the App can show the resolved outlet
  before the next config snapshot arrives.
- `error` (string, present when `ok` is false): API error message, e.g.
  `code expired or used`.

The codec rejects an `enroll_result` with `ok:true` but no `booth_id`, and one
with `ok:false` but no `error`.

### Nested status shapes

Plan §3.3 fixes the `status` top-level keys but leaves `devices[]`, `media`
and `outbox` as placeholders. They use the same keys as the heartbeat
§7.3/API fields so the Supervisor can forward them directly:

- `devices[]`: `role`, `driver`, optional `model`, `health`, optional `code`,
  optional `local_override`.
- `media`: `sheets_remaining`, `low`.
- `outbox`: `outbox`, `uploads`, `print` (the three heartbeat queue depths).
- `inventory_hash` and `inventory` (Stage 6a-2 addition, optional): the
  App's discovery inventory. The Supervisor forwards the list to the heartbeat
  only when the hash changes and the API retains the last non-null list.
  `inventory` is an opaque JSON array or object; absent means no report.

`role` uses the HAL `DeviceRole` values (`camera`, `trigger`, `printer`,
`payment_terminal`, `scanner`) and `health` uses `HealthState` (`ok`,
`degraded`, `faulted`, `missing`, `disabled`).

## Cloud client shapes

`Bykami.Booth.Core.Cloud.BoothApiClient` implements the API 4a contract:
`EnrollAsync`, `HeartbeatAsync`, `GetConfigAsync`, `PostEventsAsync`,
`PostDiagnosticsAsync`. Every request sends `Bykami-Booth-Version`,
`Bykami-Booth-Component` and `User-Agent: bykami-booth/<version>`; booth
requests send `Authorization: Bearer`; creating POSTs send `Idempotency-Key`
(enroll derives a key from the code, events from the event IDs, diagnostics
uses the command id); config sends `If-None-Match` when an ETag is supplied.
`server_time` is read from the response body where present and falls back to
`Bykami-Server-Time` for 304/config responses. The error envelope
`{error, code?}` maps to `BoothApiException`; HTTP 426 or
`code:"upgrade_required"` maps to `BoothUpgradeRequiredException`. Network
errors and timeouts map to `BoothApiTransportException`; caller cancellation
still propagates as `OperationCanceledException`; malformed successful
responses map to `BoothApiProtocolException`.

## Supervisor notes (Stage 6a-2)

- The device settings file is `<root>/device.json` (the path the App already
  uses). Plan §3.6's `config/device.json` is doc drift; both processes read the
  same file. `api_base_url` defaults to `https://app.bykami.id`.
- The pipe server verifies that the connecting client's image path is under
  the Booth `versions` directory when running from
  `versions\<v>\supervisor\`. Development and tests use `--client-root <dir>`
  to allow a different root.
- On service stop the Supervisor sends `exit` with reason `restart`; the
  updater (Stage 6c-1b2) sends `exit` with reason `update` during swap and
  rollback, then waits briefly for the client to disconnect.

## Supervisor updater notes (Stage 6c-1b2)

- **Update phases reported to the App:** `available` (release desired and
  installable), `downloading`, `verifying` (manifest/signature, archive layout
  and self-test), `awaiting_idle` (staged artifact waiting for idle/window),
  `swapping`, `committed` (after boot probation) and `rolled_back` (with the
  failed target); `idle` clears the status. `target` is the target version or
  null. The heartbeat payload's `update.state`/`update.target` mirror the same
  updater state (with `update.error` carrying the last safe failure reason).
- **State on disk:** `<root>/state/update.json` is written atomically
  (`state/current-version` too) and holds `current`, `previous`, `pending`,
  `attempts`, `bad`, `floor`, `stage`, `since`, `last_error`. Stages are
  `idle`, `downloading`, `verifying`, `awaiting_idle`, `swapping`,
  `rolled_back`.
- **Config:** the Supervisor fetches `GET /v1/booth/config` via
  `BoothApiClient` with its booth bearer, caches the ETag, refreshes when the
  heartbeat `config_version` changes or every 5 minutes, and parses the doc
  with `BoothConfig` to read `update_window` and `outlet.timezone`.
- **Idle gate:** `Updates.Plan` receives the outlet-local time, activity from
  `SupervisorState` (fresh idle/closed/maintenance wait out the 30 s attract
  grace; live session, unknown session state, pending print or capture defer),
  the signed floor, the API `min_version` and the release/manifest `urgent`
  flag. When the App has not reported a status within the 30 s timeout the
  updater opens `booth.db` read-only and proceeds only when no live session row
  (`awaiting_payment`/`open`) exists.
- **Swap/restart:** after the App exits (`exit {reason:update}`) the updater
  updates `current-version`, swaps the root Launcher when its SHA-256 differs
  from `launcher_sha256`, calls `ChangeServiceConfig` for the new Supervisor
  image path and spawns `Bykami.Booth.Supervisor.exe --restart-service`
  detached. `--restart-service` runs without the host: it stops the
  `BykamiBooth` service, waits for stopped, starts it and waits for running
  (30 s timeouts), exiting 0 on success and 1 with stderr on failure.
- **Boot verification:** a Supervisor started with
  `update.json.pending == its version`, `state\current-version == pending` and
  stage `swapping`/`verifying` persists `attempts = attempts + 1` first;
  `attempts > 3` rolls back immediately. Otherwise it waits up to 120 s for
  the App `hello` with the target version plus an `idle` status, then holds a
  10 min probation where two App hello restarts or a watchdog kill roll back.
  Success persists `current`, `previous`, clears `pending`, sets stage `idle`,
  prunes `versions/` to current + previous and reports `committed`. Rollback
  writes `current-version` and the service image path back to `previous`, exits
  or kills the App, restarts the previous Supervisor with `--restart-service`,
  marks the target `bad`, clears `pending`, sets stage `rolled_back` and
  reports `rolled_back`.

## App integration notes (Stage 6a-3b)

- **Credential:** the App unprotects `<root>/secrets/credential.bin` with DPAPI
  LocalMachine and parses the same envelope with
  `Bykami.Booth.Core.Cloud.BoothCredential`. A missing or invalid file means
  "not enrolled" without crashing; the token is never logged.
- **Status mapping:** `printing` (active print job) > `session` (a live
  `awaiting_payment` or `open` session) > `closed` (local temporary close or
  cloud hours/override in the outlet timezone) > `maintenance` (unconfigured
  production booth, maintenance flag, recovery, or unhealthy printer) >
  `idle`. `media.low` is `sheets_remaining <= 50`. `outbox` counts unsent
  non-upload outbox rows, `uploads` counts unsent `kind='upload'` rows, and
  `print` counts `queued`/`printing` print jobs. `inventory_hash` travels on
  every status when an inventory exists; the full `inventory` list is included
  only when the hash changes (and after a pipe reconnect).
- **Config:** fetched at startup when enrolled, on `config_available`, on
  `reload_config`, and every 5 minutes with `If-None-Match`. `ApplyPending`
  runs only while idle (`!printing`, no job, no live session, no recovery); a
  live session keeps its stored package. The applied snapshot is restored
  from `config_snapshots` at startup even without a credential (cache, not
  dependency). In production a booth without an applied snapshot shows the
  "Booth belum dikonfigurasi" maintenance state and refuses session start;
  `--dev` keeps the built-in catalog and local PINs. Cloud `staff_pin_hash` /
  `technician_pin_hash` replace local PINs once a snapshot is applied, and an
  empty or malformed hash disables that cloud role. Successfully audited
  logins record only the role. `desired_drivers` uses
  `DriverPrecedence.Select` (local technician override > cloud desired >
  automatic) and reconciles the spooler when selected; camera drivers remain
  for the hardware stage.
- **Commands:** executed command ids are inserted into `commands_seen` once.
  `reload_config` fetches and applies at idle (`done` with a pending-idle
  detail is still done); `doctor` reports device health, queues/sim mode,
  disk, DB integrity, applied/pending config, last API result, credential and
  Supervisor state; `collect_diagnostics` uploads a sanitized ZIP (logs tail,
  doctor text, sanitized device settings/config summary, versions, OS build,
  DB counts, timestamps/inventory) of at most 10 MiB with no photos, phone
  numbers, tokens, PIN material or API keys; `clear_cache` deletes only
  `<dataRoot>/frames` contents; `restart_app` acks `done` then uses the
  existing App relaunch flag, deferring until idle unless `args.force` is
  true. `resync_frames` is wired to the frame sync in Stage 6b-1 (below);
  `reboot` remains acknowledged `rejected` until Stage 6c; unknown kinds are
  rejected.
- **Update status:** `update_status` is stored and displayed on the operator
  screen (`Pembaruan tersedia: vX` for `available`); no updater runs in 6a-3b.
- **Exit:** `exit` stops new sessions and shows maintenance. If a session is
  live the exit is deferred until the booth is idle, never cutting the
  session. Then the App sends a final maintenance `status` if the pipe is
  reachable, closes the window so the Store is disposed (WAL flushed), and
  exits 0.
- **Enrollment UI:** enrollment state (booth id, outlet name/code, API base
  URL, applied config version, Supervisor state `terhubung`/`terputus`) is
  shown to operators. Technicians get "Daftarkan booth" with an on-screen
  8-character keypad (A-Z, 2-7; uppercase with backspace/OK). Codes are
  normalized with `EnrollmentCode`; a disconnected Supervisor is reported and
  never faked. On success the App re-reads the credential and triggers a
  config fetch.

## App integration notes (Stage 6b-1)

- **Cloud client:** `BoothApiClient` adds `GetFramesAsync` (raw manifest JSON),
  `DownloadFrameAsync` (artwork bytes; non-2xx maps to `BoothApiException`, a
  body over 8 MiB to `BoothApiProtocolException`), `ReportTemplatesAsync`
  (`{"outlet","templates":[{id,name,layout,cells,sha256}]}`, always a JSON
  array even when empty, response `{"want":[...]}`) and `PutTemplateArtAsync`
  (`image/png`, requires 204). All carry the standard booth headers and bearer;
  these routes add no `Idempotency-Key` (matching Go `framesync`).
- **`FrameSyncService` (Core.Cloud):** no credential is a no-op. With one it
  fetches the manifest, calls `Frames.Sync` into `<dataRoot>/frames` (atomic
  swap, hash check, skew warning logged) and then reports the merged template
  set (built-in + synced + local). Each design's `sha256` is the SHA-256 of the
  raw overlay bytes (embedded `frame.png` or local/synced `frame.png`), or empty
  when the template has no overlay; unreadable artwork is logged and reported
  without a preview. Returned `want` hashes are uploaded only when bytes are
  known and only once per process; failures log and keep installed frames.
  Polls every 5 minutes (`DefaultInterval`) and is callable on demand; calls
  are serialized (no overlap). `LastResult`/`LastSyncAt` feed the operator
  status line and doctor text.
- **Local templates:** hand-installed designs live in
  `<configRoot>/templates/<id>/{template.json,frame.png}` (same folder shape as
  a synced or built-in template; optional). Precedence is built-in < synced
  (`<dataRoot>/frames`) < local; invalid template folders are skipped with a
  line in `logs/app.log`.
- **Refresh and commands:** the App starts the sync worker at startup (only in
  production; `--dev` and `--self-test` have no credential and never touch the
  network). After a sync that changed the frame set, or after a
  `resync_frames`/`clear_cache` command, the App reloads the active template
  list on the UI thread; `BoothWindow` keeps the current frame when it still
  exists, else falls back to the offer's template id, else the first template.
  `SimFlow.Resume` resolves a stored frame id from the active set.
  `resync_frames` now acks `done` with the sync detail, or `failed` with the
  error (or `belum terdaftar` when not enrolled).

## Cloud media, delivery and outbox (Stage 6b-2)

- **Cloud client:** `BoothApiClient` adds `CreateGalleryAsync` (POST
  `/v1/booth/galleries` `{"session_id"}` → `gallery_id`, `token`, `url`,
  `expires_at`), `CreateUploadAsync` (POST `/v1/booth/uploads` with
  `session_id`, `photo_id`, `kind`, `sha256`, `bytes`, `content_type` →
  `upload_id`, `put_url`, `expires_in` 1–300), `CompleteUploadAsync` (POST
  `/v1/booth/uploads/{id}/complete` requiring `state:"complete"`),
  `RequestDeliveryAsync` (POST `/v1/booth/deliveries` with `session_id`,
  `phone`, `consent_version` → `delivery_id`, `gallery_id`, `state`) and
  `UploadToSignedUrlAsync` (PUT raw bytes to the absolute presigned URL with
  matching `Content-Type`/`Content-Length`, no booth bearer/headers, 2xx only).
  Creation POSTs carry `Idempotency-Key`; response validation is generic and
  gallery tokens/presigned URLs are excluded from `ToString`, errors and logs.
- **Outbox:** `Store.EnqueueDeliveryUploads` queues chosen derivatives (and
  rendered clip GIFs when `features.clips`) on Delivery entry;
  `Store.EventsEnabled` appends PII-free `print.done`, `print.failed` and
  `session.closed` events. `OutboxWorker` drains due rows in the background
  with full-jitter backoff (base 1 s, cap 5 min), terminal handling for
  missing files and 400/409/410/413, gallery caching and event batches of
  ≤100/256 KiB. `SimFlow` keeps `--dev`/unconfigured local; `BoothBridge`
  starts the worker only in production and only flushes with a credential.
  Details and payloads: `booth/docs/outbox.md`.
- **Delivery screen:** with an applied config that enables
  `features.digital_delivery`, Delivery shows the gallery QR (QRCoder, async
  so the screen paints first) and the WhatsApp consent form; failures fall
  back to the existing copy. `consent_version` defaults to
  `kiosk-consent-2026-07`; the phone is never logged and the optional
  marketing box has no server field yet. Done and the print-gated Review →
  Delivery path stay available offline.
