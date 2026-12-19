CREATE TABLE booth_galleries (
  id TEXT PRIMARY KEY,
  token TEXT NOT NULL UNIQUE,
  booth_id TEXT NOT NULL REFERENCES booths(id),
  session_id TEXT NOT NULL,
  created_at INTEGER NOT NULL DEFAULT(unixepoch()),
  expires_at INTEGER NOT NULL DEFAULT(unixepoch()+2592000),
  UNIQUE(booth_id,session_id),
  UNIQUE(id,booth_id,session_id)
) STRICT;

CREATE TABLE booth_uploads (
  id TEXT PRIMARY KEY,
  gallery_id TEXT NOT NULL,
  booth_id TEXT NOT NULL,
  session_id TEXT NOT NULL,
  photo_id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('photo','clip')),
  sha256 TEXT NOT NULL CHECK(length(sha256)=64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
  content_type TEXT NOT NULL,
  bytes INTEGER NOT NULL CHECK(bytes BETWEEN 1 AND 16777216),
  object_key TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','complete')),
  created_at INTEGER NOT NULL DEFAULT(unixepoch()),
  completed_at INTEGER,
  FOREIGN KEY(gallery_id,booth_id,session_id) REFERENCES booth_galleries(id,booth_id,session_id),
  UNIQUE(booth_id,sha256)
) STRICT;
CREATE INDEX booth_gallery_files ON booth_uploads(gallery_id,state,created_at);

CREATE TABLE booth_deliveries (
  id TEXT PRIMARY KEY,
  gallery_id TEXT NOT NULL REFERENCES booth_galleries(id),
  phone TEXT NOT NULL,
  consent_version TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','sent','failed')),
  attempts INTEGER NOT NULL DEFAULT 0,
  next_at INTEGER NOT NULL DEFAULT(unixepoch()),
  last_error TEXT,
  created_at INTEGER NOT NULL DEFAULT(unixepoch()),
  sent_at INTEGER,
  UNIQUE(gallery_id,phone)
) STRICT;
CREATE INDEX booth_delivery_due ON booth_deliveries(state,next_at);
