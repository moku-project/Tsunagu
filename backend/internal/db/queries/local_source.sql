-- name: GetLocalTitleStamp :one
SELECT stamp FROM local_title_stamps WHERE path = ?;

-- name: SetLocalTitleStamp :exec
INSERT INTO local_title_stamps (path, media_id, stamp) VALUES (?, ?, ?)
ON CONFLICT(path) DO UPDATE SET media_id = excluded.media_id, stamp = excluded.stamp;

-- name: ListLocalTitleStampPaths :many
SELECT path FROM local_title_stamps;

-- name: DeleteLocalTitleStamp :exec
DELETE FROM local_title_stamps WHERE path = ?;
