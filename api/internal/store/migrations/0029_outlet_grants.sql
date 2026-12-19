-- Per-outlet access for people, by app. 'console' = admin.bykami.id today;
-- future photobooth apps add their own app slug. Absensi staffing does NOT use
-- this table (it keeps attendance_shift_staff / attendance_outlet_assignments).
CREATE TABLE outlet_grants (
  person_id  TEXT    NOT NULL REFERENCES attendance_users (id) ON DELETE CASCADE,
  outlet_id  TEXT    NOT NULL REFERENCES outlets (id) ON DELETE RESTRICT,
  app        TEXT    NOT NULL CHECK (LENGTH(app) BETWEEN 2 AND 32 AND app GLOB '[a-z]*' AND app NOT GLOB '*[^a-z0-9-]*'),
  role       TEXT    NOT NULL CHECK (LENGTH(role) BETWEEN 2 AND 32 AND role GLOB '[a-z]*' AND role NOT GLOB '*[^a-z0-9_-]*'),
  granted_by TEXT    NOT NULL CHECK (granted_by <> ''),
  granted_at INTEGER NOT NULL DEFAULT (unixepoch()),
  PRIMARY KEY (person_id, app, outlet_id)
) STRICT;

CREATE INDEX idx_outlet_grants_outlet ON outlet_grants (outlet_id, app);

-- Which outlet a bookable room is in. NULL = not mapped yet: visible to global
-- console users only. Also serves pricing FR-12 (per-outlet prices via rooms).
-- ADD COLUMN with REFERENCES is allowed because the default is NULL.
ALTER TABLE booking_resources ADD COLUMN outlet_id TEXT REFERENCES outlets (id);
CREATE INDEX idx_booking_resources_outlet ON booking_resources (outlet_id);
