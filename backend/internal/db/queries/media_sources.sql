-- name: CreateMediaSource :one
INSERT INTO media_sources (media_id, kind, extension_id, extension_name, package_name, external_id, title,
    cover_url, description, status, author, artist, web_url, priority)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetMediaSource :one
SELECT * FROM media_sources WHERE id = ?;

-- name: GetMediaSourceByIdentity :one
SELECT * FROM media_sources WHERE kind = 'extension' AND package_name = ? AND external_id = ?;

-- name: GetLocalMediaSource :one
SELECT * FROM media_sources WHERE media_id = ? AND kind = 'local';

-- name: ListMediaSources :many
SELECT * FROM media_sources WHERE media_id = ? ORDER BY priority, id;

-- name: NextMediaSourcePriority :one
SELECT CAST(COALESCE(MAX(priority) + 1, 0) AS INTEGER) AS next FROM media_sources WHERE media_id = ?;

-- name: SetMediaSourcePriority :exec
UPDATE media_sources SET priority = ? WHERE id = ?;

-- name: UpdateMediaSourceListing :one
-- Fields a listing leaves out keep their value.
UPDATE media_sources SET
    extension_name = sqlc.arg(extension_name),
    title       = COALESCE(NULLIF(sqlc.arg(title), ''), title),
    cover_url   = COALESCE(NULLIF(sqlc.narg(cover_url), ''), cover_url),
    description = COALESCE(NULLIF(sqlc.narg(description), ''), description),
    status      = COALESCE(NULLIF(sqlc.narg(status), ''), status),
    author      = COALESCE(NULLIF(sqlc.narg(author), ''), author),
    artist      = COALESCE(NULLIF(sqlc.narg(artist), ''), artist),
    web_url     = COALESCE(NULLIF(sqlc.narg(web_url), ''), web_url)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetMediaSourceWebUrl :exec
UPDATE media_sources SET web_url = ? WHERE id = ?;

-- name: MarkMediaSourceChaptersSynced :exec
UPDATE media_sources SET chapters_synced_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: MoveMediaSource :exec
UPDATE media_sources SET media_id = sqlc.arg(to_media_id), priority = sqlc.arg(priority) WHERE id = sqlc.arg(id);

-- name: DeleteMediaSource :exec
DELETE FROM media_sources WHERE id = ?;

-- name: MarkSourcesExtensionRemoved :exec
UPDATE media_sources SET extension_removed_at = CURRENT_TIMESTAMP
WHERE extension_id = ? AND extension_removed_at IS NULL;

-- name: ListDownloadedChapterIDsBySource :many
SELECT DISTINCT d.chapter_id FROM downloads d JOIN chapters c ON c.id = d.chapter_id WHERE c.source_id = ?;

-- name: MoveSourceChapters :exec
UPDATE chapters SET media_id = sqlc.arg(to_media_id) WHERE source_id = sqlc.arg(source_id);

-- name: AddMediaSyncAlias :exec
INSERT INTO media_sync_aliases (key, media_id) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET media_id = excluded.media_id;

-- name: MoveMediaSyncAliases :exec
UPDATE media_sync_aliases SET media_id = sqlc.arg(to_media_id) WHERE media_id = sqlc.arg(from_media_id);

-- name: SyncKeyTaken :one
SELECT CAST(EXISTS (SELECT 1 FROM media WHERE sync_key = sqlc.arg(key))
    OR EXISTS (SELECT 1 FROM media_sync_aliases a WHERE a.key = sqlc.arg(key)) AS BOOLEAN) AS taken;

-- name: ListSourcesOfTitles :many
-- With each extension's install state and chapter count.
SELECT sqlc.embed(s),
    CAST(COALESCE(e.installed, FALSE) AS BOOLEAN) AS available,
    CAST((SELECT COUNT(*) FROM chapters c WHERE c.source_id = s.id) AS INTEGER) AS chapter_count
FROM media_sources s LEFT JOIN extensions e ON e.id = s.extension_id
WHERE s.media_id IN (sqlc.slice('media_ids'))
ORDER BY s.media_id, s.priority;

-- name: SetMediaSourceHasSeasons :one
UPDATE media_sources SET has_seasons = ? WHERE id = ? RETURNING *;

-- name: ClearSourceGenres :exec
DELETE FROM media_source_genres WHERE source_id = ?;

-- name: AddSourceGenre :exec
INSERT INTO media_source_genres (source_id, name) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: ListSourceGenres :many
SELECT name FROM media_source_genres WHERE source_id = ? ORDER BY name;

-- name: SourceHasGenres :one
SELECT EXISTS (SELECT 1 FROM media_source_genres WHERE source_id = ?);
