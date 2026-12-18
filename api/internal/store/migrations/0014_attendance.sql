-- Outlet staff attendance — geofenced check-in with a live photo, as a PWA.
--
-- A separate set of tables in the same SQLite file as the rest of the platform,
-- prefixed `attendance_`, because the monolith shares one database and a module
-- with its own `users` table would collide with the loyalty customer accounts.
--
-- Everything here is plain SQLite: the app runs on the same box, in the same
-- process, and a check-in writes its attendance row and its notification outbox
-- row in one transaction. Nothing about a check-in needs a second service.
--
-- Photo bytes never live in these tables. They live in object storage under
-- `photo_storage_key`, and the file is purged after seven days while this row
-- stays forever. `photo_status = 'DELETED'` is the tombstone.

CREATE TABLE attendance_users (
  id            TEXT    PRIMARY KEY,
  -- Google's stable subject id. NULL until a pre-registered email first signs
  -- in with Google; the email match is what binds the row then.
  google_sub    TEXT    UNIQUE,
  email         TEXT    NOT NULL UNIQUE,
  full_name     TEXT    NOT NULL DEFAULT '',
  -- The staff code shown in notifications and exports. Not a login any more —
  -- sign-in is Google — but it is still how a human refers to a staff member.
  employee_code TEXT    UNIQUE,
  role          TEXT    NOT NULL DEFAULT 'STAFF'   CHECK (role IN ('STAFF', 'ADMIN')),
  -- A new Google account is PENDING until an admin approves it. DISABLED is
  -- the old staff member with a record that cannot sign in.
  status        TEXT    NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'ACTIVE', 'DISABLED')),
  created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_at    INTEGER NOT NULL DEFAULT (unixepoch()),
  approved_at   INTEGER,
  approved_by   TEXT REFERENCES attendance_users (id)
) STRICT;

CREATE INDEX idx_attendance_users_status ON attendance_users (status);

CREATE TABLE attendance_outlets (
  id                           TEXT    PRIMARY KEY,
  code                         TEXT    NOT NULL UNIQUE CHECK (LENGTH(code) BETWEEN 2 AND 32),
  name                         TEXT    NOT NULL,
  address                      TEXT    NOT NULL DEFAULT '',
  latitude                     REAL    NOT NULL CHECK (latitude BETWEEN -90 AND 90),
  longitude                    REAL    NOT NULL CHECK (longitude BETWEEN -180 AND 180),
  radius_meters                INTEGER NOT NULL DEFAULT 75  CHECK (radius_meters BETWEEN 20 AND 500),
  max_accuracy_meters          INTEGER NOT NULL DEFAULT 100 CHECK (max_accuracy_meters BETWEEN 20 AND 300),
  timezone                     TEXT    NOT NULL DEFAULT 'Asia/Jakarta',
  -- HH:MM, local to `timezone`.
  shift_start_time             TEXT    NOT NULL DEFAULT '11:00' CHECK (shift_start_time GLOB '[0-2][0-9]:[0-5][0-9]'),
  grace_minutes                INTEGER NOT NULL DEFAULT 0   CHECK (grace_minutes BETWEEN 0 AND 60),
  checkin_open_before_minutes  INTEGER NOT NULL DEFAULT 180 CHECK (checkin_open_before_minutes BETWEEN 0 AND 720),
  checkin_close_after_minutes  INTEGER NOT NULL DEFAULT 360 CHECK (checkin_close_after_minutes BETWEEN 0 AND 720),
  require_checkout             INTEGER NOT NULL DEFAULT 0   CHECK (require_checkout IN (0, 1)),
  is_active                    INTEGER NOT NULL DEFAULT 1   CHECK (is_active IN (0, 1)),
  created_at                   INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_at                   INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;

CREATE TABLE attendance_outlet_assignments (
  user_id    TEXT    NOT NULL REFERENCES attendance_users (id) ON DELETE CASCADE,
  outlet_id  TEXT    NOT NULL REFERENCES attendance_outlets (id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL DEFAULT (unixepoch()),
  PRIMARY KEY (user_id, outlet_id)
) STRICT;

CREATE INDEX idx_attendance_assignments_outlet ON attendance_outlet_assignments (outlet_id);

-- One row per accepted check-in or check-out. Never deleted, never edited.
CREATE TABLE attendance_logs (
  id                        TEXT    PRIMARY KEY,
  user_id                   TEXT    NOT NULL REFERENCES attendance_users (id),
  outlet_id                 TEXT    NOT NULL REFERENCES attendance_outlets (id),
  -- Local calendar date in the outlet's timezone.
  attendance_date           TEXT    NOT NULL CHECK (attendance_date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
  check_type                TEXT    NOT NULL DEFAULT 'CHECK_IN' CHECK (check_type IN ('CHECK_IN', 'CHECK_OUT')),
  -- The server's clock, UTC. Nothing the client sends decides this.
  server_timestamp_utc      INTEGER NOT NULL,
  -- Optional client hint, only ever compared to flag `LARGE_CLIENT_CLOCK_DRIFT`.
  client_captured_at_utc    INTEGER,
  latitude                  REAL    NOT NULL,
  longitude                 REAL    NOT NULL,
  gps_accuracy_meters       REAL    NOT NULL,
  distance_meters           REAL    NOT NULL,
  scheduled_shift_start     TEXT    NOT NULL,
  grace_minutes_snapshot    INTEGER NOT NULL,
  is_late                   INTEGER NOT NULL DEFAULT 0 CHECK (is_late IN (0, 1)),
  late_minutes              INTEGER NOT NULL DEFAULT 0,
  camera_facing             TEXT    NOT NULL DEFAULT 'unknown' CHECK (camera_facing IN ('user', 'environment', 'unknown')),
  photo_storage_key         TEXT,
  -- Which Storage backend holds the key ("local" or "r2"). Kept per row so a
  -- later backend switch cannot look for or purge a photo in the wrong place.
  photo_storage             TEXT    NOT NULL DEFAULT '',
  photo_mime                TEXT,
  photo_size_bytes          INTEGER,
  photo_sha256              TEXT,
  photo_status              TEXT    NOT NULL DEFAULT 'AVAILABLE' CHECK (photo_status IN ('AVAILABLE', 'DELETED')),
  photo_expires_at          INTEGER NOT NULL,
  photo_deleted_at          INTEGER,
  suspicious_flags          TEXT,
  user_agent                TEXT,
  ip_address                TEXT,
  created_at                INTEGER NOT NULL DEFAULT (unixepoch()),
  UNIQUE (user_id, outlet_id, attendance_date, check_type)
) STRICT;

CREATE INDEX idx_attendance_date_outlet ON attendance_logs (attendance_date, outlet_id);
CREATE INDEX idx_attendance_photo_expiry ON attendance_logs (photo_status, photo_expires_at);
CREATE INDEX idx_attendance_user_time ON attendance_logs (user_id, server_timestamp_utc);

-- Notifications are written in the same transaction as the check-in and sent
-- afterwards. A webhook being down is a retry, never a failed check-in.
CREATE TABLE attendance_outbox (
  id                TEXT    PRIMARY KEY,
  attendance_log_id TEXT    NOT NULL REFERENCES attendance_logs (id) ON DELETE CASCADE,
  channel           TEXT    NOT NULL CHECK (channel IN ('TELEGRAM', 'WEBHOOK')),
  status            TEXT    NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'SENT', 'FAILED')),
  attempt_count     INTEGER NOT NULL DEFAULT 0,
  next_retry_at     INTEGER NOT NULL DEFAULT (unixepoch()),
  last_error        TEXT,
  sent_at           INTEGER,
  created_at        INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;

CREATE INDEX idx_attendance_outbox_pending ON attendance_outbox (status, next_retry_at);

CREATE TABLE attendance_cleanup_runs (
  id             TEXT    PRIMARY KEY,
  started_at     INTEGER NOT NULL,
  finished_at    INTEGER,
  trigger_type   TEXT    NOT NULL CHECK (trigger_type IN ('CRON', 'MANUAL')),
  dry_run        INTEGER NOT NULL DEFAULT 0 CHECK (dry_run IN (0, 1)),
  scanned_count  INTEGER NOT NULL DEFAULT 0,
  deleted_count  INTEGER NOT NULL DEFAULT 0,
  failed_count   INTEGER NOT NULL DEFAULT 0,
  duration_ms    INTEGER NOT NULL DEFAULT 0,
  error_sample   TEXT
) STRICT;

CREATE INDEX idx_attendance_cleanup_runs_started ON attendance_cleanup_runs (started_at DESC);

CREATE TABLE attendance_audit_logs (
  id            TEXT    PRIMARY KEY,
  actor_user_id TEXT,
  action        TEXT    NOT NULL,
  entity_type   TEXT    NOT NULL,
  entity_id     TEXT,
  metadata      TEXT,
  created_at    INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;

CREATE INDEX idx_attendance_audit_created ON attendance_audit_logs (created_at DESC);

-- Sessions issued after Google sign-in. Only the SHA-256 of the cookie value is
-- stored, like the rest of the platform's sessions.
CREATE TABLE attendance_sessions (
  token_hash TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES attendance_users (id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL DEFAULT (unixepoch()),
  expires_at INTEGER NOT NULL
) STRICT;

CREATE INDEX idx_attendance_sessions_user ON attendance_sessions (user_id);
