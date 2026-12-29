-- name: CreateGenre :one
INSERT INTO genres (name) VALUES (?)
ON CONFLICT(name) DO UPDATE SET name = excluded.name
RETURNING *;

-- name: AddGenreToMedia :exec
INSERT INTO media_genres (media_id, genre_id) VALUES (?, ?)
ON CONFLICT DO NOTHING;

-- name: ClearGenresForMedia :exec
DELETE FROM media_genres WHERE media_id = ?;

-- name: ListGenresForMedia :many
SELECT g.* FROM genres g
JOIN media_genres mg ON mg.genre_id = g.id
WHERE mg.media_id = ?
ORDER BY g.name;

-- name: ListGenresByMediaIDs :many

SELECT mg.media_id, g.name
FROM genres g
JOIN media_genres mg ON mg.genre_id = g.id
WHERE mg.media_id IN (sqlc.slice('media_ids'))
ORDER BY mg.media_id, g.name;


-- name: DeleteUnusedGenres :exec
DELETE FROM genres WHERE NOT EXISTS (SELECT 1 FROM media_genres mg WHERE mg.genre_id = genres.id);
