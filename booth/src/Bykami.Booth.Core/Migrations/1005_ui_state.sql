CREATE TABLE IF NOT EXISTS sessions_ui (
    session_id TEXT PRIMARY KEY REFERENCES sessions(id), photo_deadline_at INTEGER, cut INTEGER
) STRICT;
