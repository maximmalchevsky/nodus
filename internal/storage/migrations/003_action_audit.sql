CREATE TABLE IF NOT EXISTS action_audit (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    cluster_id TEXT NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
    timestamp_ms INTEGER NOT NULL,
    action TEXT NOT NULL CHECK (length(action) > 0 AND length(action) <= 64),
    resource TEXT NOT NULL CHECK (length(resource) <= 63),
    namespace TEXT NOT NULL CHECK (length(namespace) <= 63),
    name TEXT NOT NULL CHECK (length(name) <= 253),
    outcome TEXT NOT NULL CHECK (outcome IN ('accepted', 'failed', 'unknown')),
    status INTEGER NOT NULL CHECK (status >= 0 AND status <= 599)
);

CREATE INDEX IF NOT EXISTS idx_action_audit_cluster_time
    ON action_audit (cluster_id, timestamp_ms DESC, id DESC);
