-- Permanent Mihomo per-node relay gateway configuration and sticky port bindings

CREATE TABLE IF NOT EXISTS relay_config (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    enabled INTEGER NOT NULL DEFAULT 0,
    listen_host TEXT NOT NULL DEFAULT '0.0.0.0',
    advertise_host TEXT NOT NULL DEFAULT '',
    port_start INTEGER NOT NULL DEFAULT 20000,
    port_end INTEGER NOT NULL DEFAULT 20999,
    listener_type TEXT NOT NULL DEFAULT 'mixed',
    auto_reload INTEGER NOT NULL DEFAULT 1,
    source_ids_json TEXT NOT NULL DEFAULT '[]',
    auth_enabled INTEGER NOT NULL DEFAULT 0,
    auth_username TEXT NOT NULL DEFAULT '',
    auth_password TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS relay_bindings (
    node_id TEXT PRIMARY KEY,
    port INTEGER NOT NULL UNIQUE,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_relay_bindings_port ON relay_bindings(port);
