CREATE TABLE booth_releases (
  version TEXT PRIMARY KEY,
  tag TEXT NOT NULL UNIQUE,
  manifest BLOB NOT NULL,
  signature BLOB NOT NULL CHECK(length(signature)=64),
  min_secure_version TEXT NOT NULL,
  verified_at INTEGER NOT NULL DEFAULT(unixepoch()),
  notes TEXT NOT NULL DEFAULT '',
  url TEXT NOT NULL
) STRICT;

CREATE TABLE booth_release_channels (
  channel TEXT PRIMARY KEY CHECK(channel IN ('pilot','stable')),
  version TEXT NOT NULL REFERENCES booth_releases(version),
  assigned_at INTEGER NOT NULL DEFAULT(unixepoch()),
  assigned_by TEXT NOT NULL
) STRICT;

CREATE TABLE booth_vendor_packs (
  name TEXT NOT NULL,
  version TEXT NOT NULL,
  sha256 TEXT NOT NULL CHECK(length(sha256)=64),
  manifest BLOB NOT NULL,
  signature BLOB NOT NULL CHECK(length(signature)=64),
  blob BLOB NOT NULL,
  uploaded_by TEXT NOT NULL,
  uploaded_at INTEGER NOT NULL DEFAULT(unixepoch()),
  PRIMARY KEY(name,version)
) STRICT;
