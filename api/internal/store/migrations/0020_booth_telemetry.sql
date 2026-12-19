CREATE TABLE booth_events (
  id TEXT PRIMARY KEY,
  booth_id TEXT NOT NULL REFERENCES booths(id),
  kind TEXT NOT NULL,
  at TEXT NOT NULL,
  received_at INTEGER NOT NULL DEFAULT(unixepoch()),
  session_id TEXT,
  data TEXT NOT NULL CHECK(json_valid(data))
) STRICT;
CREATE INDEX booth_event_age ON booth_events(received_at);
CREATE INDEX booth_event_history ON booth_events(booth_id,received_at);

CREATE TABLE booth_diagnostics (
  command_id TEXT PRIMARY KEY REFERENCES booth_commands(id),
  booth_id TEXT NOT NULL REFERENCES booths(id),
  received_at INTEGER NOT NULL DEFAULT(unixepoch()),
  blob BLOB NOT NULL CHECK(length(blob) BETWEEN 1 AND 10485760)
) STRICT;
