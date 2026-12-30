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

-- name: ListMediaToBackfill :many
-- Titles a source should look up in the background: the library first, then browsed titles of the kinds asked for, newest first.
SELECT m.id, CAST(m.added_at IS NOT NULL AS INTEGER) AS in_library
FROM media m
WHERE m.content_type IN (SELECT value FROM json_each(sqlc.arg(covers)))
  AND ((m.added_at IS NOT NULL AND m.extension_id IS NOT NULL)
       OR m.content_type IN (SELECT value FROM json_each(sqlc.arg(browsed))))
  AND NOT EXISTS (SELECT 1 FROM metadata_links l WHERE l.media_id = m.id AND l.provider = sqlc.arg(provider))
  AND NOT EXISTS (SELECT 1 FROM metadata_dismissed d WHERE d.media_id = m.id AND d.provider = sqlc.arg(provider))
  AND NOT EXISTS (SELECT 1 FROM metadata_misses x WHERE x.media_id = m.id AND x.provider = sqlc.arg(provider)
                  AND x.missed_at >= datetime('now', '-7 days'))
ORDER BY m.added_at IS NULL, COALESCE(m.last_viewed_at, m.updated_at) DESC, m.id
LIMIT sqlc.arg(lim);

-- name: RecordMetadataMiss :exec
INSERT INTO metadata_misses (media_id, provider, missed_at) VALUES (?, ?, CURRENT_TIMESTAMP)
ON CONFLICT (media_id, provider) DO UPDATE SET missed_at = excluded.missed_at;

-- name: MissedMetadataLately :one
SELECT EXISTS (SELECT 1 FROM metadata_misses WHERE media_id = ? AND provider = ? AND missed_at >= datetime('now', '-7 days'));

-- name: ListMetadataLinksByMediaIDs :many
SELECT * FROM metadata_links WHERE media_id IN (sqlc.slice('media_ids'));

-- name: UpsertMetadataRecord :exec
INSERT INTO metadata_records (media_id, provider, description, status, authors, artists, cover_url, start_year, is_adult, anilist_id, digest)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(media_id, provider) DO UPDATE SET
    description = excluded.description,
    status      = excluded.status,
    authors     = excluded.authors,
    artists     = excluded.artists,
    cover_url   = excluded.cover_url,
    start_year  = excluded.start_year,
    is_adult    = excluded.is_adult,
    anilist_id  = excluded.anilist_id,
    digest      = excluded.digest,
    fetched_at  = CURRENT_TIMESTAMP;

-- name: TiedAniListID :one
-- The AniList entry another provider's match ties a title to; empty when none does.
SELECT CAST(COALESCE((SELECT anilist_id FROM metadata_records
    WHERE media_id = sqlc.arg(media_id) AND provider != sqlc.arg(anilist) AND anilist_id != '' LIMIT 1), '') AS TEXT);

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

-- name: ListMediaToMatch :many
-- Every title a source's download covers, browsed ones too, so genre search finds them.
SELECT m.id, m.title, m.content_type,
    CAST(COALESCE((SELECT l.provider_id FROM metadata_links l WHERE l.media_id = m.id AND l.provider = sqlc.arg(anilist)), '') AS TEXT) AS anilist_id,
    CAST(COALESCE(l.provider_id, '') AS TEXT) AS provider_id,
    CAST(COALESCE(l.locked, 0) AS INTEGER) AS locked,
    CAST(COALESCE(l.confidence, 0) AS REAL) AS confidence,
    -- Who its sources and AniList say made it, to catch a name shared by an unrelated work.
    CAST(COALESCE((SELECT group_concat(x, char(10)) FROM (
        SELECT s.author AS x FROM media_sources s WHERE s.media_id = m.id
        UNION ALL SELECT s.artist FROM media_sources s WHERE s.media_id = m.id
        UNION ALL SELECT r.authors FROM metadata_records r WHERE r.media_id = m.id AND r.provider = sqlc.arg(anilist)
    )), '') AS TEXT) AS creators
FROM json_each(sqlc.arg(ids)) j
JOIN media m ON m.id = j.value
LEFT JOIN metadata_links l ON l.media_id = m.id AND l.provider = sqlc.arg(provider)
WHERE m.content_type IN (SELECT value FROM json_each(sqlc.arg(kinds)))
  AND NOT EXISTS (SELECT 1 FROM metadata_dismissed d WHERE d.media_id = m.id AND d.provider = sqlc.arg(provider))
ORDER BY m.id;

-- name: ListMediaIDsOfKinds :many
SELECT id FROM media WHERE content_type IN (SELECT value FROM json_each(sqlc.arg(kinds))) ORDER BY id;

-- name: ListNamesToMatch :many
SELECT t.media_id, t.name FROM json_each(sqlc.arg(ids)) j JOIN media_titles t ON t.media_id = j.value;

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
    EXISTS (SELECT 1 FROM metadata_dismissed d WHERE d.media_id = sqlc.arg(media_id) AND d.provider = sqlc.arg(provider)) AS dismissed,
    CAST(COALESCE((SELECT l.confidence FROM metadata_links l WHERE l.media_id = sqlc.arg(media_id) AND l.provider = sqlc.arg(provider)), 0) AS REAL) AS confidence,
    CAST(COALESCE((SELECT r.digest FROM metadata_records r WHERE r.media_id = sqlc.arg(media_id) AND r.provider = sqlc.arg(provider)), '') AS TEXT) AS digest;

-- name: ClearFilledMediaCover :exec
UPDATE media SET cover_path = NULL
WHERE id = sqlc.arg(id) AND cover_path = CAST(sqlc.arg(cover_path) AS TEXT) AND CAST(sqlc.arg(cover_path) AS TEXT) != '';

-- name: ListMetadataProviders :many
-- Every provider anything is stored under, to find those no longer on the server's list.
SELECT l.provider FROM metadata_links l
UNION SELECT r.provider FROM metadata_records r
UNION SELECT g.provider FROM metadata_tags g
UNION SELECT d.provider FROM metadata_dismissed d
UNION SELECT x.provider FROM metadata_misses x
UNION SELECT t.provider FROM media_titles t WHERE t.origin = 'metadata';

-- name: ListMediaWithProvider :many
SELECT l.media_id FROM metadata_links l WHERE l.provider = sqlc.arg(provider)
UNION SELECT r.media_id FROM metadata_records r WHERE r.provider = sqlc.arg(provider)
UNION SELECT g.media_id FROM metadata_tags g WHERE g.provider = sqlc.arg(provider)
UNION SELECT t.media_id FROM media_titles t WHERE t.origin = 'metadata' AND t.provider = sqlc.arg(provider);

-- name: DeleteMetadataDismissals :exec
DELETE FROM metadata_dismissed WHERE provider = ?;

-- name: DeleteMetadataMisses :exec
DELETE FROM metadata_misses WHERE provider = ?;

-- name: ListUnlinkedAutomaticMatches :many
-- Providers a title has an automatic match with and was also unlinked from, as happens when two titles merge.
SELECT l.provider FROM metadata_links l
JOIN metadata_dismissed d ON d.media_id = l.media_id AND d.provider = l.provider
WHERE l.media_id = ? AND l.locked = 0;
