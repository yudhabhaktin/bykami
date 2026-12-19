CREATE TABLE booths (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL CHECK(length(trim(name)) BETWEEN 1 AND 128),
  outlet_id TEXT NOT NULL REFERENCES outlets(id),
  placement TEXT NOT NULL DEFAULT '',
  release_pin TEXT REFERENCES booth_releases(version),
  channel TEXT NOT NULL DEFAULT 'stable' CHECK(channel IN ('stable','pilot')),
  machine TEXT CHECK(json_valid(machine)),
  created_at INTEGER NOT NULL DEFAULT(unixepoch()),
  revoked_at INTEGER
) STRICT;
CREATE UNIQUE INDEX booth_single_pilot ON booths(channel)
  WHERE channel='pilot' AND revoked_at IS NULL;

CREATE TABLE booth_tokens (
  hash BLOB PRIMARY KEY CHECK(length(hash)=32),
  booth_id TEXT NOT NULL REFERENCES booths(id),
  created_at INTEGER NOT NULL DEFAULT(unixepoch()),
  revoked_at INTEGER,
  last_used_at INTEGER
) STRICT;

CREATE TABLE booth_enrollments (
  code_hash BLOB PRIMARY KEY CHECK(length(code_hash)=32),
  booth_id TEXT NOT NULL REFERENCES booths(id),
  expires_at INTEGER NOT NULL,
  used_at INTEGER,
  created_by TEXT NOT NULL
) STRICT;
