-- name: CreateRepository :one
INSERT INTO repositories (index_url, name, content_type)
VALUES (?, ?, ?)
RETURNING *;

-- name: GetRepository :one
SELECT * FROM repositories WHERE id = ?;

-- name: GetRepositoryByURL :one
SELECT * FROM repositories WHERE index_url = ?;

-- name: ListRepositories :many
SELECT * FROM repositories ORDER BY added_at;

-- name: TouchRepositorySync :exec
UPDATE repositories SET last_synced_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: DeleteRepository :exec
DELETE FROM repositories WHERE id = ?;

-- name: UpdateRepositoryName :one
UPDATE repositories SET name = ? WHERE id = ?
RETURNING *;

-- name: UpdateRepositoryURL :exec
UPDATE repositories SET index_url = ? WHERE id = ?;

-- name: ClearRepositorySources :exec
DELETE FROM repository_sources WHERE repository_id = ?;

-- name: AddRepositorySource :exec
INSERT OR IGNORE INTO repository_sources (source_id, repository_id, package_name, name, lang) VALUES (?, ?, ?, ?, ?);

-- name: ListRepositorySourcesByIDs :many
SELECT * FROM repository_sources WHERE source_id IN (sqlc.slice('ids'));
