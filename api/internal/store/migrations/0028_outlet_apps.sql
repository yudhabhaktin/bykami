-- Per-outlet settings for apps other than Absensi (future photobooth apps).
-- Absensi keeps its typed columns on `outlets` plus attendance_* tables and is
-- never stored here. No rows are seeded: a row exists only when an app writes one.
CREATE TABLE outlet_apps (
  outlet_id  TEXT    NOT NULL REFERENCES outlets (id) ON DELETE RESTRICT,
  app        TEXT    NOT NULL
             CHECK (LENGTH(app) BETWEEN 2 AND 32 AND app GLOB '[a-z]*' AND app NOT GLOB '*[^a-z0-9-]*'
                    AND app NOT IN ('absensi', 'attendance', 'console')),
  enabled    INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  settings   TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(settings) AND json_type(settings) = 'object'),
  updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_by TEXT    NOT NULL CHECK (updated_by <> ''),
  PRIMARY KEY (outlet_id, app)
) STRICT;

CREATE INDEX idx_outlet_apps_app ON outlet_apps (app, outlet_id);

-- The 0020 rollback aid has served its purpose: no Go code reads it (verified:
-- no `attendance_outlets` reference outside migrations), and every binary since
-- 5653df8 reads `outlets`.
DROP VIEW IF EXISTS attendance_outlets;
