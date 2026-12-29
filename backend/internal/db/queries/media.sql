-- name: InsertSourceMedia :one
-- A new title from its first source; sync_key is set here because the library trigger reads it on insert.
INSERT INTO media (
    extension_id, extension_name, external_id, content_type, title, cover_path,
    status, author, artist, details_fetched_at, sync_key
) VALUES (
    sqlc.narg('extension_id'), sqlc.arg('extension_name'), sqlc.arg('external_id'), sqlc.arg('content_type'),
    sqlc.arg('title'), sqlc.narg('cover_path'), sqlc.narg('status'),
    sqlc.narg('author'), sqlc.narg('artist'),
    CASE WHEN sqlc.arg('with_details') THEN CURRENT_TIMESTAMP END, sqlc.narg('sync_key')
)
RETURNING *;

-- name: UpdateMediaBare :one
UPDATE media SET
    title = COALESCE(NULLIF(sqlc.arg('title'), ''), title),
    cover_path = COALESCE(sqlc.narg('cover_path'), cover_path)
WHERE id = sqlc.arg('id')
RETURNING *;

-- name: UpdateMediaDetails :one
UPDATE media SET
    title       = COALESCE(NULLIF(sqlc.arg('title'), ''),       title),
    cover_path  = COALESCE(NULLIF(sqlc.narg('cover_path'), ''),  cover_path),
    status      = COALESCE(NULLIF(sqlc.narg('status'), ''),      status),
    author      = COALESCE(NULLIF(sqlc.narg('author'), ''),      author),
    artist      = COALESCE(NULLIF(sqlc.narg('artist'), ''),      artist),
    details_fetched_at = CURRENT_TIMESTAMP
WHERE id = sqlc.arg('id')
RETURNING *;

-- name: GetMedia :one

SELECT * FROM media WHERE id = ?;

-- name: GetMediaBySource :one
-- The title a source's entry belongs to, whether or not it is the title's active source.
SELECT m.* FROM media m JOIN media_sources s ON s.media_id = m.id
WHERE s.kind = 'extension' AND s.package_name = ? AND s.external_id = ?;

-- name: ListMediaByIDs :many
SELECT * FROM media WHERE id IN (sqlc.slice('ids'));

-- name: AddMediaToLibrary :one

UPDATE media SET added_at = COALESCE(added_at, CURRENT_TIMESTAMP) WHERE id = ?
RETURNING *;

-- name: RemoveMediaFromLibrary :one

UPDATE media SET added_at = NULL WHERE id = ?
RETURNING *;

-- name: TouchMediaViewed :exec

UPDATE media SET last_viewed_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: MarkChaptersSynced :exec

UPDATE media SET chapters_synced_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateMediaCoverLocalPath :exec
UPDATE media SET cover_local_path = ? WHERE id = ?;

-- name: ClearMediaCoverPaths :exec
UPDATE media SET cover_local_path = NULL;

-- name: SetMediaCoverOverride :one

UPDATE media SET cover_override = ?, cover_local_path = NULL WHERE id = ? RETURNING *;

-- name: ListUpdateTargetMediaIDs :many
-- Local media (no extension) are rescanned from disk, not synced from a source.

SELECT m.id FROM media m
WHERE (
    EXISTS (
      SELECT 1 FROM media_folders mf
      JOIN folders f ON f.id = mf.folder_id
      WHERE mf.media_id = m.id AND f.include_in_update = 1
    )
    OR (
      m.added_at IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM media_folders mf2 WHERE mf2.media_id = m.id)
    )
  )
  AND NOT EXISTS (
    SELECT 1 FROM media_folders mfx
    JOIN folders fx ON fx.id = mfx.folder_id
    WHERE mfx.media_id = m.id AND fx.include_in_update = 0
  )
  AND EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id AND s.kind = 'extension' AND s.extension_id IS NOT NULL)
ORDER BY m.title;

-- name: GetLocalMediaByExternalID :one
SELECT * FROM media WHERE extension_id IS NULL AND external_id = ?;

-- name: ListLibraryMediaForExport :many
SELECT * FROM media WHERE added_at IS NOT NULL AND content_type != 'anime' ORDER BY id;

-- name: ListLocalMedia :many
SELECT * FROM media WHERE extension_id IS NULL AND extension_name = 'Local' ORDER BY title;

-- name: CreateLocalMedia :one
INSERT INTO media (
    extension_id, extension_name, external_id, content_type, title,
    cover_local_path, details_fetched_at, chapters_synced_at, added_at
) VALUES (
    NULL, 'Local', ?, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
)
RETURNING *;

-- name: CreateSourcelessMedia :one
INSERT INTO media (
    extension_id, extension_name, external_id, content_type, title,
    cover_path, added_at, details_fetched_at
) VALUES (
    NULL, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
)
RETURNING *;

-- name: UpdateSourcelessMedia :one
UPDATE media SET
    title = ?,
    cover_path = COALESCE(sqlc.narg('cover_path'), cover_path)
WHERE id = ?
RETURNING *;

-- name: UpdateLocalMedia :one
UPDATE media SET title = ?, cover_local_path = COALESCE(?, cover_local_path) WHERE id = ? RETURNING *;

-- name: DeleteMedia :exec
DELETE FROM media WHERE id = ?;

-- name: RenameLocalMedia :one
UPDATE media SET title = ?, external_id = ? WHERE id = ? RETURNING *;

-- name: PruneBrowsedMedia :many
-- Titles that were only ever browsed: outside the library, nothing recorded against them, untouched for 30 days.
DELETE FROM media WHERE id IN (
    SELECT m.id FROM media m
    WHERE m.added_at IS NULL
      AND m.external_id NOT LIKE 'local:%'
      AND COALESCE(m.last_viewed_at, m.updated_at) < datetime('now', '-30 days')
      AND NOT EXISTS (SELECT 1 FROM reading_progress x WHERE x.media_id = m.id)
      AND NOT EXISTS (SELECT 1 FROM reading_sessions x WHERE x.media_id = m.id)
      AND NOT EXISTS (SELECT 1 FROM tracker_links x WHERE x.media_id = m.id)
      -- Browsed titles are matched automatically too, so only a match picked by hand counts as something recorded.
      AND NOT EXISTS (SELECT 1 FROM metadata_links x WHERE x.media_id = m.id AND x.locked = 1)
      AND NOT EXISTS (SELECT 1 FROM media_folders x WHERE x.media_id = m.id)
      AND NOT EXISTS (SELECT 1 FROM media_automation x WHERE x.media_id = m.id)
      AND NOT EXISTS (SELECT 1 FROM media_sync_aliases x WHERE x.media_id = m.id)
      AND NOT EXISTS (SELECT 1 FROM chapters c WHERE c.media_id = m.id AND c.bookmarked)
      AND NOT EXISTS (SELECT 1 FROM chapters c JOIN downloads d ON d.chapter_id = c.id WHERE c.media_id = m.id)
      AND NOT EXISTS (SELECT 1 FROM chapters c JOIN manga_pages x ON x.chapter_id = c.id WHERE c.media_id = m.id AND x.local_path != '')
      AND NOT EXISTS (SELECT 1 FROM chapters c JOIN novel_chapter_content x ON x.chapter_id = c.id WHERE c.media_id = m.id AND x.local_path != '')
      AND NOT EXISTS (SELECT 1 FROM chapters c JOIN anime_episode_streams x ON x.chapter_id = c.id WHERE c.media_id = m.id AND x.local_path != '')
    LIMIT 500
)
RETURNING id;

-- name: SetResolvedDetails :exec
-- description is a provider's, null when the active source's applies.
UPDATE media SET description = ?, status = ?, author = ? WHERE id = ?;

-- name: ListDescriptionsByMediaIDs :many
-- A title's description: a provider's, else its active source's.
SELECT m.id, CAST(COALESCE(m.description,
    (SELECT s.description FROM media_sources s WHERE s.media_id = m.id ORDER BY s.priority, s.id LIMIT 1), '') AS TEXT) AS description
FROM media m WHERE m.id IN (sqlc.slice(ids));

-- name: ListMediaIDs :many
SELECT id FROM media ORDER BY id;

-- name: ListMediaNeedingDetails :many
-- Titles a source listed but nobody opened, newest first, skipping any tried in the last day and any
-- PruneBrowsedMedia is about to delete.
SELECT id, extension_id FROM media
WHERE details_fetched_at IS NULL AND extension_id IS NOT NULL AND extension_removed_at IS NULL
  AND COALESCE(last_viewed_at, updated_at) >= datetime('now', '-30 days')
  AND (details_attempted_at IS NULL OR details_attempted_at < datetime('now', '-1 day'))
ORDER BY id DESC
LIMIT ?;

-- name: SetDetailsAttempted :exec
UPDATE media SET details_attempted_at = CURRENT_TIMESTAMP WHERE id = ?;
