-- name: CreateChapter :one

INSERT INTO chapters (media_id, source_id, external_id, title, number, uploaded_at, source_order, scanlator, first_seen_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(source_id, external_id) DO UPDATE SET
    title = excluded.title,
    number = excluded.number,
    uploaded_at = excluded.uploaded_at,
    source_order = excluded.source_order,
    scanlator = excluded.scanlator
RETURNING *;

-- name: ListChapterUpdates :many

SELECT c.id, c.media_id, c.external_id, c.title, c.number, c.source_order, c.uploaded_at, c.first_seen_at, c.scanlator, c.bookmarked
FROM chapters c
JOIN media m ON m.id = c.media_id
WHERE m.added_at IS NOT NULL
  AND c.first_seen_at IS NOT NULL
  AND c.source_id IN (SELECT source_id FROM active_sources)
  AND (?1 IS NULL OR c.first_seen_at >= ?1)
ORDER BY c.first_seen_at DESC, c.id DESC
LIMIT ?2;

-- name: GetChapter :one
SELECT * FROM chapters WHERE id = ?;

-- name: ListChaptersByMedia :many
-- The title's chapter list: its active source's chapters.
SELECT * FROM chapters WHERE chapters.source_id = (SELECT a.source_id FROM active_sources a WHERE a.media_id = ?)
ORDER BY source_order, number;

-- name: ListChaptersBySource :many
SELECT * FROM chapters WHERE source_id = ? ORDER BY source_order, number;

-- name: CountChaptersByMediaIDs :many
-- A chapter number counts once however many scanlators released it.
SELECT c.media_id, COUNT(DISTINCT CASE WHEN c.number > 0 THEN c.number ELSE -c.id END) AS chapter_count
FROM chapters c
WHERE c.media_id IN (sqlc.slice('media_ids')) AND c.source_id IN (SELECT source_id FROM active_sources)
GROUP BY c.media_id;

-- name: GetChapterBySourceAndExternalID :one
SELECT * FROM chapters WHERE source_id = ? AND external_id = ?;

-- name: ListChapterAlternates :many
-- The same numbered chapter on the title's other sources, best first, for when its own source fails.
SELECT o.* FROM chapters c
JOIN chapters o ON o.media_id = c.media_id AND o.number = c.number AND o.source_id != c.source_id
JOIN media_sources s ON s.id = o.source_id
WHERE c.id = ? AND c.number > 0 AND s.kind = 'extension' AND s.extension_id IS NOT NULL
ORDER BY EXISTS (SELECT 1 FROM downloads d WHERE d.chapter_id = o.id AND d.status = 'done') DESC,
    s.priority, s.id, o.source_order;

-- name: UpdateChapterExternalID :exec
UPDATE chapters SET external_id = ? WHERE id = ?;

-- name: NextUnreadChapterByMediaIDs :many

-- Split lookups instead of one OR so each can use an index; the OR rescanned every chapter.
SELECT c.*
FROM chapters c
WHERE c.id IN (
  SELECT u.id FROM (
    SELECT c1.id, ROW_NUMBER() OVER (PARTITION BY c1.media_id ORDER BY c1.source_order, c1.number, c1.id) AS rn
    FROM chapters c1
    WHERE c1.media_id IN (sqlc.slice('media_ids'))
      AND c1.source_id IN (SELECT source_id FROM active_sources)
      AND NOT EXISTS (SELECT 1 FROM reading_progress rp WHERE rp.chapter_id = c1.id AND rp.completed = TRUE)
      AND (c1.number IS NULL OR c1.number <= 0 OR NOT EXISTS (
        SELECT 1 FROM chapters r
        JOIN reading_progress rp ON rp.chapter_id = r.id AND rp.completed = TRUE
        WHERE r.media_id = c1.media_id AND r.number = c1.number AND r.source_id = c1.source_id
      ))
  ) u
  WHERE u.rn = 1
);

-- name: LatestChapterByMediaIDs :many

SELECT c.*
FROM chapters c
WHERE c.media_id IN (sqlc.slice('media_ids'))
  AND c.id = (
    SELECT c2.id FROM chapters c2
    WHERE c2.media_id = c.media_id AND c2.source_id IN (SELECT source_id FROM active_sources)
    ORDER BY c2.number DESC, c2.source_order DESC
    LIMIT 1
  );

-- name: LatestSeenChapterByMediaIDs :many
-- Chapter found most recently on an active source of each title.
SELECT c.* FROM chapters c
WHERE c.id IN (
  SELECT (
    SELECT c2.id FROM chapters c2
    WHERE c2.media_id = m.id AND c2.source_id IN (SELECT source_id FROM active_sources)
      AND c2.first_seen_at IS NOT NULL
    ORDER BY c2.first_seen_at DESC, c2.id DESC
    LIMIT 1
  ) FROM media m WHERE m.id IN (sqlc.slice('media_ids'))
);

-- name: UpsertMangaPage :exec
INSERT INTO manga_pages (chapter_id, page_number, local_path)
VALUES (?, ?, ?)
ON CONFLICT(chapter_id, page_number) DO UPDATE SET local_path = excluded.local_path;

-- name: ListMangaPages :many
SELECT * FROM manga_pages WHERE chapter_id = ? ORDER BY page_number;

-- name: CountDownloadedPagesByChapterIDs :many

SELECT mp.chapter_id, COUNT(*) AS page_count
FROM manga_pages mp
WHERE mp.chapter_id IN (sqlc.slice('chapter_ids'))
  AND mp.local_path IS NOT NULL AND mp.local_path != ''
  -- Pages are written one by one; the chapter isn't downloaded until the job finishes.
  AND NOT EXISTS (
    SELECT 1 FROM downloads d
    WHERE d.chapter_id = mp.chapter_id AND d.status IN ('queued', 'downloading')
  )
GROUP BY mp.chapter_id;

-- name: UpsertNovelChapterContent :exec
INSERT INTO novel_chapter_content (chapter_id, local_path)
VALUES (?, ?)
ON CONFLICT(chapter_id) DO UPDATE SET local_path = excluded.local_path;

-- name: GetNovelChapterContent :one
SELECT * FROM novel_chapter_content WHERE chapter_id = ?;

-- name: UpsertAnimeEpisodeStream :exec
INSERT INTO anime_episode_streams (chapter_id, stream_url, local_path)
VALUES (?, ?, ?)
ON CONFLICT(chapter_id) DO UPDATE SET
    stream_url = excluded.stream_url,
    local_path = excluded.local_path;

-- name: GetAnimeEpisodeStream :one
SELECT * FROM anime_episode_streams WHERE chapter_id = ?;

-- name: ListDownloadedEpisodeStreamsByChapterIDs :many
SELECT chapter_id, local_path
FROM anime_episode_streams
WHERE chapter_id IN (sqlc.slice('chapter_ids'))
  AND local_path IS NOT NULL AND local_path != '';

-- name: ListDownloadedNovelContentByChapterIDs :many
SELECT chapter_id, local_path
FROM novel_chapter_content
WHERE chapter_id IN (sqlc.slice('chapter_ids'))
  AND local_path IS NOT NULL AND local_path != '';

-- name: ListAllMangaPagePaths :many
SELECT chapter_id, page_number, local_path FROM manga_pages
WHERE local_path IS NOT NULL AND local_path != '';

-- name: ListAllNovelContentPaths :many
SELECT chapter_id, local_path FROM novel_chapter_content
WHERE local_path IS NOT NULL AND local_path != '';

-- name: ListAllEpisodeStreamPaths :many
SELECT chapter_id, local_path FROM anime_episode_streams
WHERE local_path IS NOT NULL AND local_path != '';

-- name: ListAnyDownloadedMangaPathsForMediaIDs :many
SELECT media_id, local_path FROM (
  SELECT c.media_id AS media_id, mp.local_path AS local_path,
         ROW_NUMBER() OVER (PARTITION BY c.media_id ORDER BY mp.chapter_id, mp.page_number) AS rn
  FROM manga_pages mp
  JOIN chapters c ON c.id = mp.chapter_id
  WHERE c.media_id IN (sqlc.slice('media_ids')) AND mp.local_path IS NOT NULL AND mp.local_path != ''
) WHERE rn = 1;

-- name: ListAnyDownloadedNovelPathsForMediaIDs :many
SELECT media_id, local_path FROM (
  SELECT c.media_id AS media_id, nc.local_path AS local_path,
         ROW_NUMBER() OVER (PARTITION BY c.media_id ORDER BY nc.chapter_id) AS rn
  FROM novel_chapter_content nc
  JOIN chapters c ON c.id = nc.chapter_id
  WHERE c.media_id IN (sqlc.slice('media_ids')) AND nc.local_path IS NOT NULL AND nc.local_path != ''
) WHERE rn = 1;

-- name: ListAnyDownloadedAnimePathsForMediaIDs :many
SELECT media_id, local_path FROM (
  SELECT c.media_id AS media_id, a.local_path AS local_path,
         ROW_NUMBER() OVER (PARTITION BY c.media_id ORDER BY a.chapter_id) AS rn
  FROM anime_episode_streams a
  JOIN chapters c ON c.id = a.chapter_id
  WHERE c.media_id IN (sqlc.slice('media_ids')) AND a.local_path IS NOT NULL AND a.local_path != ''
) WHERE rn = 1;

-- name: DeleteMangaPage :exec
DELETE FROM manga_pages WHERE chapter_id = ? AND page_number = ?;

-- name: SetMangaPagePath :exec
UPDATE manga_pages SET local_path = ? WHERE chapter_id = ? AND page_number = ?;

-- name: SetNovelChapterContentPath :exec
UPDATE novel_chapter_content SET local_path = ? WHERE chapter_id = ?;

-- name: SetAnimeEpisodeStreamPath :exec
UPDATE anime_episode_streams SET local_path = ? WHERE chapter_id = ?;

-- name: GetChapterDownloadContext :one
SELECT
    c.id AS chapter_id,
    c.external_id AS source_chapter_id,
    c.title AS chapter_title,
    c.number AS chapter_number,
    s.external_id AS source_entry_id,
    m.title AS library_title,
    m.content_type AS content_type,
    e.package_name AS extension_package_name,
    -- Another chapter would get the same folder name.
    CAST(EXISTS (
        SELECT 1 FROM chapters o
        WHERE o.media_id = c.media_id AND o.id != c.id AND o.number IS c.number AND o.title IS c.title
    ) AS BOOLEAN) AS name_clash
FROM chapters c
JOIN media m ON m.id = c.media_id
JOIN media_sources s ON s.id = c.source_id
JOIN extensions e ON e.id = s.extension_id
WHERE c.id = ?;

-- name: DeleteMangaPages :exec
DELETE FROM manga_pages WHERE chapter_id = ?;

-- name: DeleteNovelChapterContent :exec
DELETE FROM novel_chapter_content WHERE chapter_id = ?;

-- name: DeleteAnimeEpisodeStream :exec
DELETE FROM anime_episode_streams WHERE chapter_id = ?;

-- name: ListRecentChapters :many
SELECT
    c.id, c.media_id, c.external_id, c.title, c.number, c.source_order, c.uploaded_at, c.scanlator, c.bookmarked
FROM chapters c
JOIN media m ON m.id = c.media_id
WHERE c.uploaded_at IS NOT NULL
  AND m.added_at IS NOT NULL
  AND c.source_id IN (SELECT source_id FROM active_sources)
  AND (?1 IS NULL OR c.uploaded_at >= ?1)
ORDER BY c.uploaded_at DESC
LIMIT ?2;

-- name: CountUnreadChaptersByMediaIDs :many

-- A chapter number is read once any scanlator's release of it is.
SELECT c.media_id AS media_id, COUNT(DISTINCT CASE WHEN c.number > 0 THEN c.number ELSE -c.id END) AS unread_count
FROM chapters c
WHERE c.media_id IN (sqlc.slice('media_ids'))
  AND c.source_id IN (SELECT source_id FROM active_sources)
  AND NOT EXISTS (SELECT 1 FROM reading_progress rp WHERE rp.chapter_id = c.id AND rp.completed = TRUE)
  AND (c.number IS NULL OR c.number <= 0 OR NOT EXISTS (
    SELECT 1 FROM chapters r
    JOIN reading_progress rp ON rp.chapter_id = r.id AND rp.completed = TRUE
    WHERE r.media_id = c.media_id AND r.number = c.number AND r.source_id = c.source_id
  ))
GROUP BY c.media_id;

-- name: ListChaptersMissingNumber :many

SELECT id, title FROM chapters WHERE number IS NULL OR number <= 0;

-- name: SetChapterNumber :exec
UPDATE chapters SET number = ? WHERE id = ?;

-- name: GetChapterContentType :one
-- Works after the extension is removed, unlike GetChapterDownloadContext, so orphaned downloads can be deleted.
SELECT m.content_type FROM chapters c JOIN media m ON m.id = c.media_id WHERE c.id = ?;

-- name: ClearChapterFirstSeen :exec
-- A source's first sync is backlog, not new releases.
UPDATE chapters SET first_seen_at = NULL WHERE source_id = ?;

-- name: ChapterHasDownload :one
SELECT EXISTS (SELECT 1 FROM downloads WHERE chapter_id = ?) AS has_download;

-- name: DeleteChapter :exec
DELETE FROM chapters WHERE id = ?;

-- name: MoveChapterProgress :exec
UPDATE OR IGNORE reading_progress SET chapter_id = sqlc.arg(to_id) WHERE chapter_id = sqlc.arg(from_id);

-- name: MoveChapterDownloads :exec
UPDATE downloads SET chapter_id = sqlc.arg(to_id) WHERE chapter_id = sqlc.arg(from_id);

-- name: MoveChapterPages :exec
UPDATE OR IGNORE manga_pages SET chapter_id = sqlc.arg(to_id) WHERE chapter_id = sqlc.arg(from_id);

-- name: MoveChapterNovelContent :exec
UPDATE OR IGNORE novel_chapter_content SET chapter_id = sqlc.arg(to_id) WHERE chapter_id = sqlc.arg(from_id);

-- name: MoveChapterEpisodeStream :exec
UPDATE OR IGNORE anime_episode_streams SET chapter_id = sqlc.arg(to_id) WHERE chapter_id = sqlc.arg(from_id);

-- name: ListChaptersByIDs :many
SELECT * FROM chapters WHERE id IN (sqlc.slice('ids'));

-- name: ListFirstMangaPagePathsByChapterIDs :many
SELECT mp.chapter_id, mp.local_path FROM manga_pages mp
WHERE mp.chapter_id IN (sqlc.slice('chapter_ids'))
  AND mp.page_number = (SELECT MIN(p2.page_number) FROM manga_pages p2 WHERE p2.chapter_id = mp.chapter_id);

-- name: SetChapterBookmarked :one
UPDATE chapters SET bookmarked = sqlc.arg(bookmarked)
WHERE id = sqlc.arg(id) AND media_id = sqlc.arg(media_id)
RETURNING *;

-- name: MoveChapterBookmark :exec
UPDATE chapters SET bookmarked = TRUE
WHERE chapters.id = sqlc.arg(to_id)
  AND (SELECT f.bookmarked FROM chapters AS f WHERE f.id = sqlc.arg(from_id));

-- name: CountBookmarkedChaptersByMediaIDs :many
SELECT c.media_id, COUNT(*) AS bookmark_count
FROM chapters c
WHERE c.media_id IN (sqlc.slice('media_ids')) AND c.bookmarked AND c.source_id IN (SELECT source_id FROM active_sources)
GROUP BY c.media_id;

-- name: ListSourceMangaPagePaths :many
-- Page rows of source titles; local rows point at the user's own files, so they're left out.
SELECT mp.chapter_id, mp.page_number, mp.local_path FROM manga_pages mp
JOIN chapters c ON c.id = mp.chapter_id
JOIN media_sources s ON s.id = c.source_id
WHERE mp.local_path IS NOT NULL AND mp.local_path != ''
  AND s.kind = 'extension';

-- name: GetNextChapterID :one
-- The chapter a reader opens after the given one: the next number on the same source.
SELECT n.id FROM chapters c
JOIN chapters n ON n.source_id = c.source_id AND n.number > c.number
WHERE c.id = ?
ORDER BY n.number, n.source_order DESC
LIMIT 1;
