-- name: CreateImportJob :one
INSERT INTO import_jobs (kind, label, tracker, content_type, repos, folders) VALUES (?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetImportJob :one
SELECT * FROM import_jobs WHERE id = ?;

-- name: ListImportJobs :many
SELECT * FROM import_jobs ORDER BY id DESC;

-- name: ListRunningImportJobs :many
SELECT * FROM import_jobs WHERE state = 'running' ORDER BY id;

-- name: StartImportJob :exec
UPDATE import_jobs SET state = 'running', keep_unmatched = ?, search_sources = ?, error = NULL WHERE id = ?;

-- name: FinishImportJob :exec
UPDATE import_jobs SET state = ?, error = ?, finished_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: DeleteImportJob :exec
DELETE FROM import_jobs WHERE id = ?;

-- name: AddImportItem :exec
INSERT INTO import_items (job_id, idx, entry, title, content_type, cover, plan, plan_detail, media_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListImportItems :many
SELECT * FROM import_items WHERE job_id = ? ORDER BY idx;

-- name: ListPendingImportItems :many
SELECT * FROM import_items WHERE job_id = ? AND outcome IS NULL ORDER BY idx;

-- name: SetImportItemPlan :exec
UPDATE import_items SET plan = ?, plan_detail = ?, media_id = ? WHERE job_id = ? AND idx = ?;

-- name: SetImportItemOutcome :exec
UPDATE import_items SET outcome = ?, error = ?, found_on = ?, media_id = ? WHERE job_id = ? AND idx = ?;

-- name: CountImportItems :many
SELECT plan, COALESCE(outcome, '') AS outcome, COUNT(*) AS n FROM import_items WHERE job_id = ? GROUP BY plan, outcome;

-- name: ListTrackedRemoteIDs :many
SELECT l.media_id, a.tracker_type, l.external_tracker_id FROM tracker_links l
JOIN tracker_accounts a ON a.id = l.tracker_account_id;

-- name: ListImportSearchSources :many
-- Installed sources of a kind, the ones the library uses most first.
SELECT sqlc.embed(e), CAST((SELECT COUNT(*) FROM media_sources s JOIN media m ON m.id = s.media_id
    WHERE s.extension_id = e.id AND m.added_at IS NOT NULL) AS INTEGER) AS titles
FROM extensions e
WHERE e.installed = TRUE AND e.enabled = TRUE AND e.content_type = ?
ORDER BY titles DESC, e.name;
