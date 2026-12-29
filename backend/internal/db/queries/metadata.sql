-- name: GetMetadataLink :one
SELECT * FROM metadata_links WHERE media_id = ? AND provider = ?;

-- name: ListMetadataLinksByMedia :many
SELECT * FROM metadata_links WHERE media_id = ?;

-- name: UpsertMetadataLink :one
INSERT INTO metadata_links (media_id, provider, provider_id, provider_url, cover_url, confidence, locked, title)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(media_id, provider) DO UPDATE SET
    title = excluded.title,
    provider_id = excluded.provider_id,
    provider_url = excluded.provider_url,
    cover_url = excluded.cover_url,
    confidence = excluded.confidence,
    locked = excluded.locked,
    matched_at = CURRENT_TIMESTAMP
RETURNING *;

-- name: BackfillMissingCoversFromMetadata :execrows
UPDATE media SET cover_path = (
    SELECT ml.cover_url FROM metadata_links ml
    WHERE ml.media_id = media.id AND ml.cover_url IS NOT NULL AND ml.cover_url != ''
    ORDER BY ml.confidence DESC LIMIT 1
)
WHERE (cover_path IS NULL OR cover_path = '')
  AND (cover_local_path IS NULL OR cover_local_path = '')
  AND (cover_override IS NULL OR cover_override = '')
  AND EXISTS (
    SELECT 1 FROM metadata_links ml
    WHERE ml.media_id = media.id AND ml.cover_url IS NOT NULL AND ml.cover_url != ''
  );

-- name: GetMediaMetadataCover :one
SELECT cover_url FROM metadata_links
WHERE media_id = ? AND cover_url IS NOT NULL AND cover_url != ''
ORDER BY confidence DESC LIMIT 1;

-- name: DeleteMetadataLink :exec
DELETE FROM metadata_links WHERE media_id = ? AND provider = ?;

-- name: ListMediaIDsWithoutMetadataLink :many

SELECT m.id
FROM media m
WHERE m.added_at IS NOT NULL
  AND m.extension_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM metadata_links ml WHERE ml.media_id = m.id AND ml.provider = 'anilist')
  AND NOT EXISTS (SELECT 1 FROM metadata_dismissed d WHERE d.media_id = m.id AND d.provider = 'anilist')
  AND (m.metadata_search_failed_at IS NULL OR m.metadata_search_failed_at < datetime('now', '-7 days'));

-- name: SetMediaMetadataSearchFailed :exec
UPDATE media SET metadata_search_failed_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: ListMetadataLinksByMediaIDs :many
SELECT * FROM metadata_links WHERE media_id IN (sqlc.slice('media_ids'));

-- name: UpsertMetadataRecord :exec
INSERT INTO metadata_records (media_id, provider, description, status, authors, cover_url, start_year, is_adult)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(media_id, provider) DO UPDATE SET
    description = excluded.description,
    status      = excluded.status,
    authors     = excluded.authors,
    cover_url   = excluded.cover_url,
    start_year  = excluded.start_year,
    is_adult    = excluded.is_adult,
    fetched_at  = CURRENT_TIMESTAMP;

-- name: DeleteMetadataRecord :exec
DELETE FROM metadata_records WHERE media_id = ? AND provider = ?;

-- name: ListMetadataRecords :many
SELECT * FROM metadata_records WHERE media_id = ?;

-- name: ClearMetadataTags :exec
DELETE FROM metadata_tags WHERE media_id = ? AND provider = ?;

-- name: AddMetadataTag :exec
-- A name listed twice keeps its strongest role and weight.
INSERT INTO metadata_tags (media_id, provider, name, role, weight, spoiler)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(media_id, provider, name) DO UPDATE SET
    role    = CASE WHEN metadata_tags.role = 'genre' THEN 'genre' ELSE excluded.role END,
    weight  = MAX(metadata_tags.weight, excluded.weight),
    spoiler = metadata_tags.spoiler AND excluded.spoiler;

-- name: ListMetadataTags :many
SELECT * FROM metadata_tags WHERE media_id = ?;

-- name: GapFillMediaCover :exec
UPDATE media SET cover_path = NULLIF(CAST(sqlc.arg(cover_path) AS TEXT), '')
WHERE id = sqlc.arg(id)
  AND (cover_path IS NULL OR cover_path = '')
  AND (cover_local_path IS NULL OR cover_local_path = '')
  AND (cover_override IS NULL OR cover_override = '');

-- name: ListMediaForMangaBaka :many
-- Comics and novels worth matching: the library, local titles, anything read, and anything browsed recently.
SELECT m.id, m.title, m.content_type,
    CAST(COALESCE((SELECT l.provider_id FROM metadata_links l WHERE l.media_id = m.id AND l.provider = 'anilist'), '') AS TEXT) AS anilist_id,
    CAST(COALESCE((SELECT l.provider_id FROM metadata_links l WHERE l.media_id = m.id AND l.provider = 'mangabaka'), '') AS TEXT) AS mangabaka_id,
    CAST(COALESCE((SELECT l.locked FROM metadata_links l WHERE l.media_id = m.id AND l.provider = 'mangabaka'), 0) AS INTEGER) AS mangabaka_locked,
    -- Who its sources and AniList say made it, to catch a name shared by an unrelated series.
    CAST(COALESCE((SELECT group_concat(x, char(10)) FROM (
        SELECT s.author AS x FROM media_sources s WHERE s.media_id = m.id
        UNION ALL SELECT s.artist FROM media_sources s WHERE s.media_id = m.id
        UNION ALL SELECT r.authors FROM metadata_records r WHERE r.media_id = m.id AND r.provider = 'anilist'
    )), '') AS TEXT) AS creators
FROM media m
WHERE m.content_type IN ('manga', 'novel')
  AND NOT EXISTS (SELECT 1 FROM metadata_dismissed d WHERE d.media_id = m.id AND d.provider = 'mangabaka')
  AND (m.added_at IS NOT NULL
       OR m.external_id LIKE 'local:%'
       OR COALESCE(m.last_viewed_at, m.updated_at) >= datetime('now', '-30 days')
       OR EXISTS (SELECT 1 FROM reading_progress x WHERE x.media_id = m.id))
ORDER BY m.id;

-- name: ListComicAndNovelNames :many
SELECT t.media_id, t.name FROM media_titles t JOIN media m ON m.id = t.media_id
WHERE m.content_type IN ('manga', 'novel');

-- name: DismissMetadata :exec
INSERT OR IGNORE INTO metadata_dismissed (media_id, provider) VALUES (?, ?);

-- name: UndismissMetadata :exec
DELETE FROM metadata_dismissed WHERE media_id = ? AND provider = ?;

-- name: ListDismissedMetadata :many
SELECT provider FROM metadata_dismissed WHERE media_id = ?;

-- name: GetMetadataStanding :one
SELECT
    EXISTS (SELECT 1 FROM media WHERE media.id = sqlc.arg(media_id)) AS present,
    CAST(COALESCE((SELECT l.provider_id FROM metadata_links l WHERE l.media_id = sqlc.arg(media_id) AND l.provider = sqlc.arg(provider)), '') AS TEXT) AS provider_id,
    CAST(COALESCE((SELECT l.locked FROM metadata_links l WHERE l.media_id = sqlc.arg(media_id) AND l.provider = sqlc.arg(provider)), 0) AS INTEGER) AS locked,
    EXISTS (SELECT 1 FROM metadata_dismissed d WHERE d.media_id = sqlc.arg(media_id) AND d.provider = sqlc.arg(provider)) AS dismissed;

-- name: ClearFilledMediaCover :exec
UPDATE media SET cover_path = NULL
WHERE id = sqlc.arg(id) AND cover_path = CAST(sqlc.arg(cover_path) AS TEXT) AND CAST(sqlc.arg(cover_path) AS TEXT) != '';
