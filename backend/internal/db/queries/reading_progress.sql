-- name: ListReadingProgressByMedia :many
-- Copies mirrored onto chapters another source serves are left out.
SELECT rp.* FROM reading_progress rp JOIN chapters c ON c.id = rp.chapter_id
WHERE rp.media_id = ? AND c.source_id IN (SELECT source_id FROM active_sources) ORDER BY rp.updated_at DESC;

-- name: MarkChapterCompleted :one
-- A mark leaves the reading position alone.
INSERT INTO reading_progress (media_id, chapter_id, completed) VALUES (?, ?, TRUE)
ON CONFLICT(media_id, chapter_id) DO UPDATE SET completed = TRUE, updated_at = CURRENT_TIMESTAMP
RETURNING *;

-- name: MarkChapterUnread :one
-- Unread starts the chapter over.
INSERT INTO reading_progress (media_id, chapter_id, completed) VALUES (?, ?, FALSE)
ON CONFLICT(media_id, chapter_id) DO UPDATE SET completed = FALSE, progress = 0,
    position_seconds = NULL, position_at = NULL, updated_at = CURRENT_TIMESTAMP
RETURNING *;

-- name: CarryReadingProgress :exec
-- Another source's copy of the chapter, kept as it stands, times included.
INSERT INTO reading_progress (media_id, chapter_id, progress, completed, position_seconds, duration_seconds, position_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(media_id, chapter_id) DO NOTHING;

-- name: ClearReadingPage :exec
DELETE FROM reading_pages WHERE chapter_id = ?;

-- name: RecordReadingProgress :one
-- Never clears completed.
INSERT INTO reading_progress (media_id, chapter_id, progress, completed, position_seconds, duration_seconds, position_at)
VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(media_id, chapter_id) DO UPDATE SET
    progress = excluded.progress,
    completed = reading_progress.completed OR excluded.completed,
    position_seconds = excluded.position_seconds,
    duration_seconds = excluded.duration_seconds,
    position_at = CURRENT_TIMESTAMP,
    updated_at = CURRENT_TIMESTAMP
RETURNING *;

-- name: ListReadingProgressByChapterIDs :many

SELECT * FROM reading_progress
WHERE chapter_id IN (sqlc.slice('chapter_ids'));

-- name: ListReadingProgressByMediaIDs :many

SELECT rp.* FROM reading_progress rp JOIN chapters c ON c.id = rp.chapter_id
WHERE rp.media_id IN (sqlc.slice('media_ids')) AND c.source_id IN (SELECT source_id FROM active_sources)
ORDER BY rp.media_id, rp.updated_at DESC;

-- name: LatestReadingProgressByMediaIDs :many
-- Newest progress per title, as the library's LAST_READ_AT sort uses.
SELECT rp.* FROM reading_progress rp
WHERE rp.id IN (
  SELECT (
    SELECT rp2.id FROM reading_progress rp2
    WHERE rp2.media_id = m.id
    ORDER BY rp2.updated_at DESC, rp2.id DESC
    LIMIT 1
  ) FROM media m WHERE m.id IN (sqlc.slice('media_ids'))
);

-- name: MaxReadChapterNumber :one

SELECT CAST(COALESCE(MAX(c.number), 0) AS REAL) AS max_number
FROM reading_progress rp
JOIN chapters c ON c.id = rp.chapter_id
WHERE rp.media_id = ? AND rp.completed = 1;

-- name: ListCompletedChapterTitles :many

SELECT c.number, c.title
FROM reading_progress rp
JOIN chapters c ON c.id = rp.chapter_id
WHERE rp.media_id = ? AND rp.completed = 1;

-- name: MarkChaptersReadUpToNumber :exec

INSERT INTO reading_progress (media_id, chapter_id, completed)
SELECT sqlc.arg(media_id), c.id, TRUE
FROM chapters c
WHERE c.media_id = sqlc.arg(media_id)
  AND c.number > 0 AND c.number <= sqlc.arg(up_to)
ON CONFLICT(media_id, chapter_id) DO UPDATE SET
    completed = TRUE, updated_at = CURRENT_TIMESTAMP
WHERE reading_progress.completed = 0;

-- name: ListReadingProgressBySource :many
-- Mirrored copies included.
SELECT rp.* FROM reading_progress rp JOIN chapters c ON c.id = rp.chapter_id
WHERE c.source_id = ? ORDER BY rp.updated_at DESC;

-- name: SetReadingPage :exec
INSERT INTO reading_pages (chapter_id, page) VALUES (?, ?)
ON CONFLICT(chapter_id) DO UPDATE SET page = excluded.page;

-- name: ListReadingPagesByChapterIDs :many
SELECT * FROM reading_pages WHERE chapter_id IN (sqlc.slice('chapter_ids'));

-- name: SetReadingProgressTime :exec
-- Same format as CURRENT_TIMESTAMP, so it sorts among the rest.
UPDATE reading_progress SET updated_at = datetime(CAST(sqlc.arg(read_at_ms) AS INTEGER) / 1000, 'unixepoch') WHERE chapter_id = sqlc.arg(chapter_id);

-- name: ImportChapterHistory :exec
-- Skipped when history already reaches that far, so restoring twice doesn't double count.
INSERT OR IGNORE INTO reading_sessions (id, media_id, start_chapter_id, end_chapter_id, started_at, ended_at, duration_ms)
SELECT sqlc.arg(id), sqlc.arg(media_id), sqlc.arg(chapter_id), sqlc.arg(chapter_id), sqlc.arg(started_at), sqlc.arg(ended_at), sqlc.arg(duration_ms)
WHERE NOT EXISTS (
    SELECT 1 FROM reading_sessions WHERE end_chapter_id = sqlc.arg(chapter_id) AND ended_at >= sqlc.arg(ended_at)
);

-- name: ListChapterHistoryByMedia :many
SELECT end_chapter_id AS chapter_id, CAST(MAX(ended_at) AS INTEGER) AS last_read, CAST(SUM(duration_ms) AS INTEGER) AS read_duration
FROM reading_sessions
WHERE media_id = ? AND end_chapter_id IS NOT NULL AND hidden = 0
GROUP BY end_chapter_id;

-- name: HasUnreadMarksBetween :one
-- Chapters marked unread, not just never opened.
SELECT CAST(EXISTS (
    SELECT 1 FROM reading_progress rp JOIN chapters c ON c.id = rp.chapter_id
    WHERE rp.media_id = sqlc.arg(media_id) AND rp.completed = 0 AND rp.position_at IS NULL
      AND c.number > sqlc.arg(above) AND c.number <= sqlc.arg(up_to)
) AS BOOLEAN) AS marked;
