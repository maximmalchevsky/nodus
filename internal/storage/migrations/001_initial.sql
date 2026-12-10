CREATE TABLE IF NOT EXISTS schema_migrations (
    version INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    theme TEXT NOT NULL DEFAULT 'system',
    density TEXT NOT NULL DEFAULT 'comfortable',
    updated_at TEXT NOT NULL
);

INSERT OR IGNORE INTO settings (id, theme, density, updated_at)
VALUES (1, 'system', 'comfortable', datetime('now'));

CREATE TABLE IF NOT EXISTS clusters (
    id TEXT PRIMARY KEY,
    display_name TEXT NOT NULL,
    context_name TEXT NOT NULL,
    server_url TEXT NOT NULL,
    source TEXT NOT NULL,
    insecure_tls INTEGER NOT NULL DEFAULT 0,
    credentials_path TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
