-- Multiple shifts per outlet, assigned per staff member.
--
-- An outlet keeps its own shift list (name, start, end, grace, weekdays), and
-- staff are assigned to shifts rather than to the outlet as a whole: being
-- assigned to a shift is what grants outlet access. Check-in still keeps one
-- CHECK_IN / CHECK_OUT pair per staff per outlet per day; the log snapshots
-- which shift (or "Semua shift" combo) the pair covered.
--
-- The legacy single-shift outlet columns and attendance_outlet_assignments
-- are left in place and kept in sync by the application so a rollback to the
-- previous binary still reads a coherent configuration.

CREATE TABLE attendance_shifts (
  id            TEXT    PRIMARY KEY,
  outlet_id     TEXT    NOT NULL REFERENCES attendance_outlets (id) ON DELETE CASCADE,
  name          TEXT    NOT NULL CHECK (LENGTH(TRIM(name)) BETWEEN 1 AND 40),
  -- HH:MM in the outlet's timezone; same-day shifts only (end > start).
  start_time    TEXT    NOT NULL CHECK (start_time GLOB '[0-2][0-9]:[0-5][0-9]'),
  end_time      TEXT    NOT NULL CHECK (end_time GLOB '[0-2][0-9]:[0-5][0-9]'),
  grace_minutes INTEGER NOT NULL DEFAULT 0 CHECK (grace_minutes BETWEEN 0 AND 60),
  -- ISO weekdays as a bitmask: bit 0 = Monday ... bit 6 = Sunday.
  days_mask     INTEGER NOT NULL DEFAULT 127 CHECK (days_mask BETWEEN 1 AND 127),
  is_active     INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0, 1)),
  created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_at    INTEGER NOT NULL DEFAULT (unixepoch()),
  UNIQUE (outlet_id, name)
) STRICT;

CREATE INDEX idx_attendance_shifts_outlet ON attendance_shifts (outlet_id, start_time);

CREATE TABLE attendance_shift_staff (
  shift_id   TEXT    NOT NULL REFERENCES attendance_shifts (id) ON DELETE CASCADE,
  user_id    TEXT    NOT NULL REFERENCES attendance_users (id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL DEFAULT (unixepoch()),
  PRIMARY KEY (shift_id, user_id)
) STRICT;

CREATE INDEX idx_attendance_shift_staff_user ON attendance_shift_staff (user_id);

-- Log snapshots of the covered shift(s). coverage_shift_ids is the sorted,
-- comma-joined shift id list used to look up whether a shift still has rows.
ALTER TABLE attendance_logs ADD COLUMN shift_label TEXT NOT NULL DEFAULT '';
ALTER TABLE attendance_logs ADD COLUMN scheduled_shift_end TEXT NOT NULL DEFAULT '';
ALTER TABLE attendance_logs ADD COLUMN coverage_shift_ids TEXT NOT NULL DEFAULT '';

-- Every existing outlet gets one shift rebuilt from its old single-shift
-- columns: start = shift_start_time, end = start + checkin_close_after_minutes
-- (clamped inside the same local day), grace = grace_minutes.
INSERT INTO attendance_shifts (id, outlet_id, name, start_time, end_time, grace_minutes, days_mask, is_active, created_at, updated_at)
SELECT
  lower(hex(randomblob(16))),
  o.id,
  'Shift 1',
  o.shift_start_time,
  CASE
    WHEN (CAST(substr(o.shift_start_time, 1, 2) AS INTEGER) * 60
        + CAST(substr(o.shift_start_time, 4, 2) AS INTEGER)
        + MAX(o.checkin_close_after_minutes, 1)) >= 1440
      THEN '23:59'
    ELSE printf(
      '%02d:%02d',
      (CAST(substr(o.shift_start_time, 1, 2) AS INTEGER) * 60
        + CAST(substr(o.shift_start_time, 4, 2) AS INTEGER)
        + MAX(o.checkin_close_after_minutes, 1)) / 60,
      (CAST(substr(o.shift_start_time, 1, 2) AS INTEGER) * 60
        + CAST(substr(o.shift_start_time, 4, 2) AS INTEGER)
        + MAX(o.checkin_close_after_minutes, 1)) % 60
    )
  END,
  o.grace_minutes,
  127,
  1,
  unixepoch(),
  unixepoch()
FROM attendance_outlets o;

-- Existing outlet assignments become assignments to that outlet's shift.
INSERT INTO attendance_shift_staff (shift_id, user_id, created_at)
SELECT s.id, a.user_id, unixepoch()
  FROM attendance_outlet_assignments a
  JOIN attendance_shifts s ON s.outlet_id = a.outlet_id;

-- Backfill the shift snapshot on existing logs from the outlet's first shift
-- (there is exactly one shift per outlet at this point).
UPDATE attendance_logs
   SET shift_label = COALESCE((SELECT s.name FROM attendance_shifts s WHERE s.outlet_id = attendance_logs.outlet_id ORDER BY s.start_time, s.id LIMIT 1), ''),
       scheduled_shift_end = COALESCE((SELECT s.end_time FROM attendance_shifts s WHERE s.outlet_id = attendance_logs.outlet_id ORDER BY s.start_time, s.id LIMIT 1), ''),
       coverage_shift_ids = COALESCE((SELECT s.id FROM attendance_shifts s WHERE s.outlet_id = attendance_logs.outlet_id ORDER BY s.start_time, s.id LIMIT 1), '')
 WHERE shift_label = '';
