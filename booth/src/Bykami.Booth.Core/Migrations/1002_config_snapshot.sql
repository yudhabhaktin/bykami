CREATE TABLE IF NOT EXISTS config_snapshots (
    version INTEGER PRIMARY KEY, body TEXT NOT NULL, fetched_at INTEGER NOT NULL, applied_at INTEGER
) STRICT;
