CREATE TABLE booth_status (
  booth_id TEXT PRIMARY KEY REFERENCES booths(id),
  heartbeat TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(heartbeat)),
  inventory TEXT CHECK(json_valid(inventory)),
  heartbeat_at INTEGER,
  last_seen_supervisor INTEGER,
  last_seen_app INTEGER,
  pilot_since INTEGER
) STRICT;

CREATE TABLE booth_status_log (
  id INTEGER PRIMARY KEY,
  booth_id TEXT NOT NULL REFERENCES booths(id),
  at INTEGER NOT NULL DEFAULT(unixepoch()),
  app_state TEXT,
  update_state TEXT
) STRICT;

CREATE TABLE booth_commands (
  id TEXT PRIMARY KEY,
  booth_id TEXT NOT NULL REFERENCES booths(id),
  kind TEXT NOT NULL CHECK(kind IN ('reload_config','resync_frames','clear_cache','doctor','collect_diagnostics','restart_app','reboot')),
  args TEXT NOT NULL CHECK(json_valid(args)),
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL DEFAULT(unixepoch()),
  expires_at INTEGER NOT NULL,
  delivered_at INTEGER,
  acked_at INTEGER,
  status TEXT,
  detail TEXT
) STRICT;
CREATE INDEX booth_queue ON booth_commands(booth_id,created_at);

CREATE TABLE booth_configs (
  version INTEGER PRIMARY KEY AUTOINCREMENT,
  scope TEXT NOT NULL CHECK(scope IN ('global','outlet','booth')),
  scope_id TEXT NOT NULL CHECK((scope='global')=(scope_id='')),
  body TEXT NOT NULL CHECK(json_type(body)='object'),
  published_by TEXT NOT NULL,
  published_at INTEGER NOT NULL DEFAULT(unixepoch())
) STRICT;
CREATE INDEX booth_config_lookup ON booth_configs(scope,scope_id,version DESC);

INSERT INTO booth_configs(scope,scope_id,body,published_by) VALUES('global','','{
  "opening_hours":{"open":"10:00","close":"22:00"},
  "closed_dates":[], "open_override":"closed",
  "catalog":{"packages":[{"id":"standard","price_idr":0}]},
  "features":{"digital_delivery":false,"clips":true,"payment_mode":"cashier"},
  "consent_version":"1","retention_days":7,
  "texts":{"welcome":"Selamat datang"},"desired_drivers":{},
  "staff_pin_hash":"","technician_pin_hash":"",
  "update_window":{"start":"22:30","end":"09:30"},"heartbeat_interval_s":30
}','system');

-- A move can otherwise decrease max(version). Shared master edits (including
-- attendance writes) must also invalidate a cached resolved document.
CREATE TRIGGER booth_move AFTER UPDATE OF outlet_id,placement ON booths
WHEN OLD.outlet_id<>NEW.outlet_id OR OLD.placement<>NEW.placement
BEGIN
  INSERT INTO booth_configs(scope,scope_id,body,published_by)
  VALUES('booth',NEW.id,coalesce((SELECT body FROM booth_configs WHERE scope='booth'
    AND scope_id=NEW.id ORDER BY version DESC LIMIT 1),'{}'),'system');
END;

CREATE TRIGGER booth_outlet_change AFTER UPDATE OF code,name,address,timezone,latitude,longitude,is_active ON outlets
WHEN EXISTS(SELECT 1 FROM booths WHERE outlet_id=NEW.id)
BEGIN
  INSERT INTO booth_configs(scope,scope_id,body,published_by)
  VALUES('outlet',NEW.id,coalesce((SELECT body FROM booth_configs WHERE scope='outlet'
    AND scope_id=NEW.id ORDER BY version DESC LIMIT 1),'{}'),'system');
END;

-- Explicit channel changes and re-enrollment start a new observation.
CREATE TRIGGER booth_reset_pilot AFTER UPDATE OF channel,release_pin,machine ON booths
WHEN NEW.channel<>OLD.channel OR NEW.release_pin IS NOT OLD.release_pin OR NEW.machine IS NOT OLD.machine
BEGIN
  UPDATE booth_status SET pilot_since=NULL WHERE booth_id=NEW.id;
END;
