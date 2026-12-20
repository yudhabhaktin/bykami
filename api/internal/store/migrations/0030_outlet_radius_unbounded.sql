-- bykami:foreign-keys-off
-- Remove the 500 m ceiling on an outlet's geofence radius.
--
-- SQLite has no ALTER CONSTRAINT, so the master table is rebuilt exactly as it
-- is (same columns, defaults and other CHECKs) with radius_meters >= 1 instead
-- of BETWEEN 20 AND 500. The migration runner disables foreign_keys on one
-- pinned connection for this file so dropping the old table cannot cascade to
-- or reject the children that reference outlets; it runs foreign_key_check
-- before committing and restores foreign_keys afterwards. The booth trigger
-- (0024) lives on this table and is recreated at the end.

CREATE TABLE outlets_new (
  id                           TEXT    PRIMARY KEY,
  code                         TEXT    NOT NULL UNIQUE CHECK (LENGTH(code) BETWEEN 2 AND 32),
  name                         TEXT    NOT NULL,
  address                      TEXT    NOT NULL DEFAULT '',
  latitude                     REAL    NOT NULL CHECK (latitude BETWEEN -90 AND 90),
  longitude                    REAL    NOT NULL CHECK (longitude BETWEEN -180 AND 180),
  radius_meters                INTEGER NOT NULL DEFAULT 75  CHECK (radius_meters >= 1),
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

INSERT INTO outlets_new (
  id, code, name, address, latitude, longitude, radius_meters, max_accuracy_meters,
  timezone, shift_start_time, grace_minutes, checkin_open_before_minutes,
  checkin_close_after_minutes, require_checkout, is_active, created_at, updated_at
)
SELECT
  id, code, name, address, latitude, longitude, radius_meters, max_accuracy_meters,
  timezone, shift_start_time, grace_minutes, checkin_open_before_minutes,
  checkin_close_after_minutes, require_checkout, is_active, created_at, updated_at
FROM outlets;

DROP TABLE outlets;
ALTER TABLE outlets_new RENAME TO outlets;

CREATE TRIGGER booth_outlet_change AFTER UPDATE OF code,name,address,timezone,latitude,longitude,is_active ON outlets
WHEN EXISTS(SELECT 1 FROM booths WHERE outlet_id=NEW.id)
BEGIN
  INSERT INTO booth_configs(scope,scope_id,body,published_by)
  VALUES('outlet',NEW.id,coalesce((SELECT body FROM booth_configs WHERE scope='outlet'
    AND scope_id=NEW.id ORDER BY version DESC LIMIT 1),'{}'),'system');
END;
