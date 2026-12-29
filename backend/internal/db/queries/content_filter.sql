-- name: ListContentFilterRules :many
SELECT * FROM content_filter_rules ORDER BY category, field, keyword;

-- name: CreateContentFilterRule :one
INSERT INTO content_filter_rules (category, field, keyword, min_weight, block_level, is_default)
VALUES (?, ?, ?, ?, ?, 0)
ON CONFLICT(field, keyword, category) DO UPDATE SET
    min_weight = excluded.min_weight,
    block_level = excluded.block_level
RETURNING *;

-- name: DeleteContentFilterRule :exec
DELETE FROM content_filter_rules WHERE id = ?;

-- name: DeleteUserContentFilterRules :exec
DELETE FROM content_filter_rules WHERE is_default = 0;

-- name: SetMediaContentBlockRank :exec
UPDATE media SET content_block_rank = ? WHERE id = ?;

-- name: SetMediaContentBlockRanks :exec
-- ranks maps each media id to its rank; rank 0 clears it.
UPDATE media SET content_block_rank = NULLIF(json_extract(sqlc.arg(ranks), '$."' || id || '"'), 0)
WHERE id IN (SELECT CAST(key AS INTEGER) FROM json_each(sqlc.arg(ranks)));

-- name: ListRecomputableMediaIDs :many
SELECT id FROM media m
WHERE m.added_at IS NOT NULL OR m.content_block_rank IS NOT NULL
   OR EXISTS (SELECT 1 FROM media_genres mg WHERE mg.media_id = m.id)
   OR EXISTS (SELECT 1 FROM metadata_records r WHERE r.media_id = m.id AND r.is_adult = 1)
ORDER BY id;

-- name: GetContentFilterInputs :one
SELECT m.title, CAST(COALESCE(m.description,
        (SELECT s.description FROM media_sources s WHERE s.media_id = m.id ORDER BY s.priority, s.id LIMIT 1), '') AS TEXT) AS description,
    EXISTS (SELECT 1 FROM metadata_records r WHERE r.media_id = m.id AND r.is_adult = 1) AS adult
FROM media m WHERE m.id = ?;

-- name: ListMediaIDsWithoutProviderTags :many
-- Library titles a provider matched but kept no tags for, and not fetched from it in the last month.
SELECT m.id
FROM media m
JOIN metadata_links ml ON ml.media_id = m.id AND ml.provider = sqlc.arg(provider)
WHERE m.added_at IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM metadata_tags t WHERE t.media_id = m.id AND t.provider = sqlc.arg(provider))
  AND NOT EXISTS (SELECT 1 FROM metadata_records r WHERE r.media_id = m.id AND r.provider = sqlc.arg(provider)
                  AND r.fetched_at >= datetime('now', '-30 days'));

-- name: LibraryTagFacets :many
SELECT t.id AS id,
       t.name AS name,
       CAST(COUNT(*) AS INTEGER) AS count,
       CAST(COALESCE(MAX(mt.weight), 0) AS INTEGER) AS max_weight
FROM media_tags mt
JOIN tags t ON t.id = mt.tag_id
JOIN media m ON m.id = mt.media_id
WHERE m.added_at IS NOT NULL
GROUP BY t.id
HAVING COUNT(*) >= sqlc.arg('min_count')
ORDER BY count DESC, name;

-- name: LibraryGenreFacets :many
SELECT g.id AS id,
       g.name AS name,
       CAST(COUNT(*) AS INTEGER) AS count,
       CAST(0 AS INTEGER) AS max_weight
FROM media_genres mg
JOIN genres g ON g.id = mg.genre_id
JOIN media m ON m.id = mg.media_id
WHERE m.added_at IS NOT NULL
GROUP BY g.id
HAVING COUNT(*) >= sqlc.arg('min_count')
ORDER BY count DESC, name;
