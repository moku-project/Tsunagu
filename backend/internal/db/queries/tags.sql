-- name: CreateTag :one
INSERT INTO tags (name) VALUES (?)
ON CONFLICT(name) DO UPDATE SET name = excluded.name
RETURNING *;

-- name: AddTagToMedia :exec
INSERT INTO media_tags (media_id, tag_id, weight) VALUES (?, ?, ?)
ON CONFLICT(media_id, tag_id) DO UPDATE SET weight = MAX(weight, excluded.weight);

-- name: ListTagsWithWeightForMedia :many
SELECT t.name AS name, mt.weight AS weight
FROM tags t
JOIN media_tags mt ON mt.tag_id = t.id
WHERE mt.media_id = ?
ORDER BY mt.weight DESC, t.name;

-- name: ListTagsByMediaIDs :many

SELECT mt.media_id, t.name
FROM tags t
JOIN media_tags mt ON mt.tag_id = t.id
WHERE mt.media_id IN (sqlc.slice('media_ids'))
ORDER BY mt.media_id, t.name;


-- name: ClearTagsForMedia :exec
DELETE FROM media_tags WHERE media_id = ?;

-- name: DeleteUnusedTags :exec
DELETE FROM tags WHERE NOT EXISTS (SELECT 1 FROM media_tags mt WHERE mt.tag_id = tags.id);
