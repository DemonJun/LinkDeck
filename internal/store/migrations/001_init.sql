-- LinkDeck initial schema (SQLite WAL)

CREATE TABLE IF NOT EXISTS meta_state (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

INSERT OR IGNORE INTO meta_state (key, value) VALUES ('snapshot_rev', '1');

CREATE TABLE IF NOT EXISTS sources (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    type TEXT NOT NULL, -- url | text | manual
    parser TEXT NOT NULL DEFAULT 'auto',
    masked_host TEXT NOT NULL DEFAULT '',
    url_encrypted TEXT NOT NULL DEFAULT '',
    payload_encrypted TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    interval_minutes INTEGER NOT NULL DEFAULT 360,
    paused INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'pending',
    last_error TEXT NOT NULL DEFAULT '',
    active_node_count INTEGER NOT NULL DEFAULT 0,
    upload_bytes INTEGER,
    download_bytes INTEGER,
    total_bytes INTEGER,
    expire_at TEXT,
    raw_userinfo TEXT NOT NULL DEFAULT '',
    userinfo_sampled_at TEXT,
    last_synced_at TEXT,
    last_attempted_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS source_snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    source_id INTEGER NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    content_sha TEXT NOT NULL,
    success INTEGER NOT NULL,
    raw_count INTEGER NOT NULL DEFAULT 0,
    parsed_count INTEGER NOT NULL DEFAULT 0,
    skipped_count INTEGER NOT NULL DEFAULT 0,
    active_count INTEGER NOT NULL DEFAULT 0,
    added_count INTEGER NOT NULL DEFAULT 0,
    removed_count INTEGER NOT NULL DEFAULT 0,
    changed_count INTEGER NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    raw_userinfo TEXT NOT NULL DEFAULT '',
    skip_reasons_json TEXT NOT NULL DEFAULT '[]',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_source_snapshots_source ON source_snapshots(source_id, created_at DESC);

CREATE TABLE IF NOT EXISTS nodes (
    id TEXT PRIMARY KEY,
    revision INTEGER NOT NULL DEFAULT 1,
    fingerprint TEXT NOT NULL UNIQUE,
    route_key TEXT NOT NULL,
    name TEXT NOT NULL,
    region TEXT NOT NULL DEFAULT 'OTHER',
    protocol TEXT NOT NULL,
    server_masked TEXT NOT NULL,
    port INTEGER NOT NULL,
    params_encrypted TEXT NOT NULL,
    revoked INTEGER NOT NULL DEFAULT 0,
    revoked_at TEXT,
    revoke_reason TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_nodes_route_key ON nodes(route_key);

CREATE TABLE IF NOT EXISTS source_nodes (
    source_id INTEGER NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    source_entry_name TEXT NOT NULL,
    active INTEGER NOT NULL DEFAULT 1,
    miss_count INTEGER NOT NULL DEFAULT 0,
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    PRIMARY KEY (source_id, node_id)
);

CREATE INDEX IF NOT EXISTS idx_source_nodes_node ON source_nodes(node_id);

CREATE TABLE IF NOT EXISTS probe_results (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id TEXT NOT NULL,
    node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    node_revision INTEGER NOT NULL,
    target TEXT NOT NULL, -- base | chatgpt_web | gemini_web
    runner_id TEXT NOT NULL,
    address_family TEXT NOT NULL,
    rule_version TEXT NOT NULL,
    status TEXT NOT NULL, -- pass | fail | unknown | stale
    latency_ms INTEGER,
    http_status INTEGER NOT NULL DEFAULT 0,
    exit_evidence TEXT NOT NULL DEFAULT '',
    reason_code TEXT NOT NULL DEFAULT '',
    reason_detail TEXT NOT NULL DEFAULT '',
    checked_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_probe_results_lookup ON probe_results(node_id, target, checked_at DESC);
CREATE INDEX IF NOT EXISTS idx_probe_results_checked ON probe_results(checked_at DESC);

CREATE TABLE IF NOT EXISTS releases (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    seq INTEGER NOT NULL UNIQUE,
    version TEXT NOT NULL UNIQUE,
    snapshot_rev INTEGER NOT NULL,
    candidate_hash TEXT NOT NULL,
    runner_id TEXT NOT NULL,
    address_family TEXT NOT NULL,
    rule_version TEXT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    members_json TEXT NOT NULL,
    is_active INTEGER NOT NULL DEFAULT 0,
    published_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS release_artifacts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    release_id INTEGER NOT NULL REFERENCES releases(id) ON DELETE CASCADE,
    format TEXT NOT NULL,
    scope TEXT NOT NULL,
    content_type TEXT NOT NULL,
    payload_encrypted TEXT NOT NULL,
    masked_body TEXT NOT NULL,
    etag TEXT NOT NULL,
    node_count INTEGER NOT NULL DEFAULT 0,
    node_ids_json TEXT NOT NULL DEFAULT '[]',
    UNIQUE(release_id, format, scope)
);

CREATE TABLE IF NOT EXISTS feed_tokens (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    prefix TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    allowed_formats_json TEXT NOT NULL,
    allowed_scopes_json TEXT NOT NULL,
    revoked INTEGER NOT NULL DEFAULT 0,
    revoked_at TEXT,
    expires_at TEXT,
    last_used_at TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS jobs (
    id TEXT PRIMARY KEY,
    type TEXT NOT NULL,
    target_ref TEXT NOT NULL,
    idempotency_key TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    progress INTEGER NOT NULL DEFAULT 0,
    total INTEGER NOT NULL DEFAULT 0,
    summary TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    completed_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_jobs_created ON jobs(created_at DESC);

CREATE TABLE IF NOT EXISTS audit_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    detail TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_audit_events_created ON audit_events(created_at DESC);
