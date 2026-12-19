CREATE TABLE IF NOT EXISTS commands_seen (
    id TEXT PRIMARY KEY, received_at INTEGER NOT NULL, finished_at INTEGER, status TEXT
) STRICT;
