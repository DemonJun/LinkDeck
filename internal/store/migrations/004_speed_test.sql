-- Per-source opt-in download speed test flag and speed_results table

ALTER TABLE sources ADD COLUMN speed_test_enabled INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS speed_results (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id TEXT NOT NULL,
    node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    node_revision INTEGER NOT NULL,
    status TEXT NOT NULL, -- pass | fail
    bytes INTEGER NOT NULL DEFAULT 0,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    speed_mbps REAL NOT NULL DEFAULT 0,      -- MB/s (MiB/s or decimal? bytes / 1024 / 1024 / s)
    speed_megabits REAL NOT NULL DEFAULT 0,  -- Mbps (bytes * 8 / 1_000_000 / s)
    error_detail TEXT NOT NULL DEFAULT '',
    tested_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_speed_results_node ON speed_results(node_id, id DESC);
