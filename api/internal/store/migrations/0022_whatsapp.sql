CREATE TABLE whatsapp_settings (
  id INTEGER PRIMARY KEY CHECK(id=1),
  template TEXT NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT(unixepoch()),
  updated_by TEXT NOT NULL
) STRICT;
