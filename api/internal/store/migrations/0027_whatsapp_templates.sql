-- Append-only versions of the text sent around a gallery link. The newest row
-- wins and older rows are the audit trail. No row means the code default.
CREATE TABLE whatsapp_templates (
  version    INTEGER PRIMARY KEY AUTOINCREMENT,
  body       TEXT NOT NULL CHECK(length(body) BETWEEN 1 AND 1000 AND instr(body,'{link}')>0),
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL DEFAULT(unixepoch())
) STRICT;
