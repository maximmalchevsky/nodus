-- name: GetSettings :one
SELECT theme, density FROM settings WHERE id = 1;

-- name: UpdateSettings :one
UPDATE settings
SET theme = ?, density = ?, updated_at = ?
WHERE id = 1
RETURNING theme, density;

-- name: ListClusters :many
SELECT id, display_name, context_name, server_url, source, insecure_tls, credentials_path, created_at, updated_at
FROM clusters
ORDER BY created_at ASC;

-- name: GetCluster :one
SELECT id, display_name, context_name, server_url, source, insecure_tls, credentials_path, created_at, updated_at
FROM clusters
WHERE id = ?;

-- name: InsertCluster :one
INSERT INTO clusters (
    id, display_name, context_name, server_url, source, insecure_tls, credentials_path, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id, display_name, context_name, server_url, source, insecure_tls, credentials_path, created_at, updated_at;

-- name: DeleteCluster :exec
DELETE FROM clusters
WHERE id = ?;
