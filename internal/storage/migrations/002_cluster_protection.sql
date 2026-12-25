CREATE TABLE IF NOT EXISTS cluster_protection (
    cluster_id TEXT PRIMARY KEY REFERENCES clusters(id) ON DELETE CASCADE,
    environment TEXT NOT NULL DEFAULT '' CHECK (environment IN ('', 'development', 'staging', 'production')),
    protected INTEGER NOT NULL DEFAULT 0 CHECK (protected IN (0, 1)),
    updated_at TEXT NOT NULL
);
