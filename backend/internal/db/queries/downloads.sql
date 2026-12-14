-- name: EnqueueDownload :one
-- No row when the chapter is already queued, downloading, or downloaded.
INSERT INTO downloads (chapter_id, status, position)
SELECT sqlc.arg(chapter_id), 'queued', COALESCE((SELECT MAX(position) FROM downloads WHERE status = 'queued'), 0) + 1
WHERE NOT EXISTS (
    SELECT 1 FROM downloads d
    WHERE d.chapter_id = sqlc.arg(chapter_id) AND d.status IN ('queued', 'downloading')
)
-- Files on record, whatever the download history says: a new download would
-- replace (and, failing, used to delete) the copy already there.
AND NOT EXISTS (SELECT 1 FROM manga_pages mp WHERE mp.chapter_id = sqlc.arg(chapter_id) AND mp.local_path IS NOT NULL AND mp.local_path != '')
AND NOT EXISTS (SELECT 1 FROM novel_chapter_content nc WHERE nc.chapter_id = sqlc.arg(chapter_id) AND nc.local_path IS NOT NULL AND nc.local_path != '')
AND NOT EXISTS (SELECT 1 FROM anime_episode_streams a WHERE a.chapter_id = sqlc.arg(chapter_id) AND a.local_path IS NOT NULL AND a.local_path != '')
RETURNING *;

-- name: ListQueuedDownloads :many
SELECT * FROM downloads WHERE status = 'queued' ORDER BY position;

-- name: CountDownloadsByStatus :many

SELECT status, COUNT(*) AS count FROM downloads GROUP BY status;

-- name: ClaimNextQueuedDownload :one
UPDATE downloads SET status = 'downloading', progress = 0
WHERE id = (SELECT id FROM downloads WHERE status = 'queued' ORDER BY position LIMIT 1)
RETURNING *;

-- name: UpdateDownloadProgress :exec
UPDATE downloads SET status = ?, progress = ? WHERE id = ?;

-- name: CompleteDownload :exec
UPDATE downloads SET status = 'done', progress = 1, completed_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: FailDownload :exec
UPDATE downloads SET status = 'failed', error = ? WHERE id = ?;

-- name: DeleteDownload :exec
DELETE FROM downloads WHERE id = ?;

-- name: RequeueOrphanedDownloads :exec
UPDATE downloads SET status = 'queued', progress = 0 WHERE status = 'downloading';

-- name: UpdateDownloadStats :exec
UPDATE downloads SET status = ?, progress = ?, downloaded_bytes = ?, bytes_per_sec = ? WHERE id = ?;

-- name: GetLatestDownloadForChapter :one
SELECT * FROM downloads WHERE chapter_id = ? ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: GetLatestDownloadsByChapterIDs :many

SELECT d.* FROM downloads d
WHERE d.chapter_id IN (sqlc.slice('chapter_ids'))
  AND d.id = (
    SELECT d2.id FROM downloads d2
    WHERE d2.chapter_id = d.chapter_id
    ORDER BY d2.created_at DESC LIMIT 1
  );

-- name: RetryDownload :one
UPDATE downloads SET status = 'queued', progress = 0, error = NULL, downloaded_bytes = NULL, bytes_per_sec = NULL
WHERE id = ? AND status = 'failed'
RETURNING *;

-- name: DeleteDownloadByChapter :exec
DELETE FROM downloads WHERE chapter_id = ?;

-- name: GetQueuedDownloadByChapter :one
SELECT * FROM downloads WHERE chapter_id = ? AND status = 'queued';

-- name: SetDownloadPosition :exec
UPDATE downloads SET position = ? WHERE id = ?;

-- name: ClearDownloads :exec
DELETE FROM downloads WHERE status IN ('queued', 'failed');

-- name: ListAllDownloads :many
SELECT d.*, c.media_id AS media_id FROM downloads d JOIN chapters c ON c.id = d.chapter_id ORDER BY
  CASE d.status WHEN 'downloading' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END,
  d.position,
  d.created_at DESC;

-- name: DeleteDownloadsByChapters :exec
DELETE FROM downloads WHERE chapter_id IN (sqlc.slice('chapter_ids'));

-- name: CountDownloadedChaptersByMediaIDs :many

-- Requires actual current file presence, not just a job row that once said
-- "done" -- otherwise deleted/relocated downloads stay counted forever.
SELECT c.media_id AS media_id, COUNT(DISTINCT c.id) AS download_count
FROM downloads d
JOIN chapters c ON c.id = d.chapter_id
WHERE c.media_id IN (sqlc.slice('media_ids'))
  AND d.status = 'done'
  AND (
    EXISTS (SELECT 1 FROM manga_pages mp WHERE mp.chapter_id = c.id AND mp.local_path IS NOT NULL AND mp.local_path != '')
    OR EXISTS (SELECT 1 FROM novel_chapter_content nc WHERE nc.chapter_id = c.id AND nc.local_path IS NOT NULL AND nc.local_path != '')
    OR EXISTS (SELECT 1 FROM anime_episode_streams a WHERE a.chapter_id = c.id AND a.local_path IS NOT NULL AND a.local_path != '')
  )
GROUP BY c.media_id;

-- name: ClearDownloadsByStatus :exec
DELETE FROM downloads WHERE status IN (sqlc.slice('statuses'));

-- name: ListDownloadsWithRecentDone :many
SELECT d.*, c.media_id AS media_id FROM downloads d JOIN chapters c ON c.id = d.chapter_id
WHERE d.status != 'done'
   OR d.id IN (SELECT id FROM downloads WHERE status = 'done' ORDER BY completed_at DESC LIMIT sqlc.arg(done_limit))
ORDER BY
  CASE d.status WHEN 'downloading' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END,
  d.position,
  d.created_at DESC;
