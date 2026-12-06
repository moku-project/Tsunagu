-- name: AddTitleName :exec
INSERT INTO media_titles (media_id, name, normalized, origin, source_id, provider, kind)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: DeleteSourceTitleNames :exec
DELETE FROM media_titles WHERE source_id = ?;

-- name: DeleteMetadataTitleNames :exec
DELETE FROM media_titles WHERE media_id = ? AND origin = 'metadata' AND provider = ?;

-- name: ListTitleNames :many
SELECT * FROM media_titles WHERE media_id = ? ORDER BY origin DESC, id;

-- name: ListTitleNamesByMediaIDs :many
SELECT * FROM media_titles WHERE media_id IN (sqlc.slice('media_ids')) ORDER BY media_id, origin DESC, id;

-- name: MoveSourceTitleNames :exec
UPDATE media_titles SET media_id = sqlc.arg(to_media_id) WHERE source_id = sqlc.arg(source_id);

-- name: ListSourcesWithoutNames :many
-- Sources whose name isn't recorded yet: every source once, the first time the server starts with names.
SELECT s.id, s.media_id, s.title FROM media_sources s
WHERE s.title != '' AND NOT EXISTS (SELECT 1 FROM media_titles t WHERE t.source_id = s.id);

-- name: ListLibraryTitleNames :many
-- The names of every title in the library of one content type, for comparing against.
SELECT t.media_id, t.normalized FROM media_titles t JOIN media m ON m.id = t.media_id
WHERE m.added_at IS NOT NULL AND m.content_type = ?;

-- name: ListTitlesWithTheSameMetadata :many
-- Titles linked to the same metadata entry as the given title: the same work, certainly.
SELECT DISTINCT o.media_id FROM metadata_links l
JOIN metadata_links o ON o.provider = l.provider AND o.provider_id = l.provider_id AND o.media_id != l.media_id
WHERE l.media_id = ?;

-- name: ListTitlesWithOtherMetadata :many
-- Titles linked to a different entry of a provider the given title is linked to: a different work.
SELECT DISTINCT o.media_id FROM metadata_links l
JOIN metadata_links o ON o.provider = l.provider AND o.provider_id != l.provider_id AND o.media_id != l.media_id
WHERE l.media_id = ?;

-- name: MetadataConflict :one
-- A provider entry each of two titles is linked to, where they differ; empty when they agree or either
-- isn't linked.
SELECT a.provider, a.provider_id AS a_id, b.provider_id AS b_id FROM metadata_links a
JOIN metadata_links b ON b.provider = a.provider AND b.provider_id != a.provider_id
WHERE a.media_id = ? AND b.media_id = ?
LIMIT 1;

-- name: ListLibraryDuplicatePairs :many
-- Pairs of library titles of the same content type that are linked to the same metadata entry or share a
-- normalized name, minus pairs linked to different entries and pairs the user dismissed. Candidates come
-- from the two indexed joins, so this doesn't compare every pair of titles.
WITH pairs AS (
    SELECT la.media_id AS a, lb.media_id AS b, 1 AS same_metadata FROM metadata_links la
    JOIN metadata_links lb ON lb.provider = la.provider AND lb.provider_id = la.provider_id AND lb.media_id > la.media_id
    UNION
    SELECT ta.media_id, tb.media_id, 0 FROM media_titles ta
    JOIN media_titles tb ON tb.normalized = ta.normalized AND tb.media_id > ta.media_id
)
SELECT p.a AS media_a, p.b AS media_b, CAST(MAX(p.same_metadata) AS BOOLEAN) AS same_metadata
FROM pairs p JOIN media ma ON ma.id = p.a JOIN media mb ON mb.id = p.b
WHERE ma.added_at IS NOT NULL AND mb.added_at IS NOT NULL AND ma.content_type = mb.content_type
  AND NOT EXISTS (SELECT 1 FROM metadata_links la JOIN metadata_links lb
          ON lb.provider = la.provider AND lb.provider_id != la.provider_id
          WHERE la.media_id = p.a AND lb.media_id = p.b)
  AND NOT EXISTS (SELECT 1 FROM media_not_duplicates d WHERE d.media_a = p.a AND d.media_b = p.b)
GROUP BY p.a, p.b
ORDER BY same_metadata DESC, p.a, p.b
LIMIT ?;

-- name: ListDismissedDuplicates :many
SELECT CAST(CASE WHEN media_a = sqlc.arg(media_id) THEN media_b ELSE media_a END AS INTEGER) AS other
FROM media_not_duplicates WHERE media_a = sqlc.arg(media_id) OR media_b = sqlc.arg(media_id);

-- name: DismissDuplicate :exec
INSERT OR IGNORE INTO media_not_duplicates (media_a, media_b) VALUES (?, ?);

-- name: ListMetadataLinksWithoutNames :many
-- Metadata matches whose names aren't recorded: those made before names were kept.
SELECT l.media_id, l.provider_id FROM metadata_links l
WHERE l.provider = ? AND NOT EXISTS (
    SELECT 1 FROM media_titles t WHERE t.media_id = l.media_id AND t.origin = 'metadata' AND t.provider = l.provider
);
