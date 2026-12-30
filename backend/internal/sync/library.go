package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titlematch"
	"tsunagu/backend/internal/titles"
)

// chapterUnread holds for chapter c when no copy of its number, from any scanlator, is read; matches CountUnreadChaptersByMediaIDs.
const chapterUnread = `NOT EXISTS (SELECT 1 FROM reading_progress rp WHERE rp.chapter_id = c.id AND rp.completed = TRUE)
	AND (c.number IS NULL OR c.number <= 0 OR NOT EXISTS (
	SELECT 1 FROM chapters r JOIN reading_progress rp ON rp.chapter_id = r.id AND rp.completed = TRUE
	WHERE r.media_id = c.media_id AND r.number = c.number AND r.source_id = c.source_id))`

type LibraryQuery struct {
	ContentType    string
	InLibrary      *bool
	UnreadOnly     bool
	DownloadedOnly bool
	BookmarkedOnly bool
	TagIDs         []int64
	GenreIDs       []int64
	FolderID       *int64
	Search         string
	SortBy         string
	Ascending      bool
	Limit          int
	Offset         int

	// GenreNames match a genre or a tag ignoring case; all of them unless AnyGenre.
	GenreNames []string
	AnyGenre   bool
	// Statuses are matched by their stored spelling, so ON_HIATUS finds Hiatus.
	Statuses []string

	ContentFilterRank int
}

func (s *Syncer) QueryLibrary(ctx context.Context, q LibraryQuery) ([]sqlcgen.Medium, int, error) {
	var where []string
	var args []interface{}

	switch {
	case q.InLibrary != nil && *q.InLibrary:
		where = append(where, "m.added_at IS NOT NULL")
	case q.InLibrary != nil && !*q.InLibrary:
		where = append(where, "m.added_at IS NULL")
	}
	if q.ContentType != "" {
		where = append(where, "m.content_type = ?")
		args = append(args, q.ContentType)
	}
	if q.Search != "" {
		// Any name the title goes by matches, in any script, ignoring accents and punctuation.
		cond := "m.title LIKE '%' || ? || '%'"
		args = append(args, q.Search)
		if n := titlematch.Normalize(q.Search); n != "" {
			cond = "(" + cond + " OR EXISTS (SELECT 1 FROM media_titles t WHERE t.media_id = m.id AND t.normalized LIKE '%' || ? || '%'))"
			args = append(args, n)
		}
		where = append(where, cond)
	}
	if q.FolderID != nil {
		where = append(where, "m.id IN (SELECT media_id FROM media_folders WHERE folder_id = ?)")
		args = append(args, *q.FolderID)
	}
	if len(q.TagIDs) > 0 {
		cond, a := hasAll("media_tags", "tag_id", q.TagIDs)
		where = append(where, cond)
		args = append(args, a...)
	}
	if len(q.GenreIDs) > 0 {
		cond, a := hasAll("media_genres", "genre_id", q.GenreIDs)
		where = append(where, cond)
		args = append(args, a...)
	}
	if len(q.GenreNames) > 0 {
		// One source calls Isekai a genre and another a tag, so a pick finds either.
		const hasGenre = "(EXISTS (SELECT 1 FROM media_genres mg JOIN genres g ON g.id = mg.genre_id WHERE mg.media_id = m.id AND g.name COLLATE NOCASE IN (%[1]s))" +
			" OR EXISTS (SELECT 1 FROM media_tags mt JOIN tags t ON t.id = mt.tag_id WHERE mt.media_id = m.id AND t.name COLLATE NOCASE IN (%[1]s)))"
		if q.AnyGenre {
			where = append(where, fmt.Sprintf(hasGenre, strings.TrimSuffix(strings.Repeat("?,", len(q.GenreNames)), ",")))
			for range 2 {
				for _, n := range q.GenreNames {
					args = append(args, strings.TrimSpace(n))
				}
			}
		} else {
			for _, n := range q.GenreNames {
				where = append(where, fmt.Sprintf(hasGenre, "?"))
				args = append(args, strings.TrimSpace(n), strings.TrimSpace(n))
			}
		}
	}
	if len(q.Statuses) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(q.Statuses)), ",")
		where = append(where, "m.status IN ("+ph+")")
		for _, s := range q.Statuses {
			args = append(args, titles.Status(s))
		}
	}
	if q.ContentFilterRank > 0 {
		where = append(where, "(m.content_block_rank IS NULL OR m.content_block_rank > ?)")
		args = append(args, q.ContentFilterRank)
	}
	if q.UnreadOnly {
		where = append(where, `EXISTS (
			SELECT 1 FROM chapters c
			WHERE c.media_id = m.id AND c.source_id IN (SELECT source_id FROM active_sources) AND `+chapterUnread+`)`)
	}
	if q.BookmarkedOnly {
		where = append(where, `EXISTS (SELECT 1 FROM chapters c WHERE c.media_id = m.id AND c.bookmarked)`)
	}
	if q.DownloadedOnly {
		// IN, not a correlated EXISTS: the finished downloads are listed once instead of once per title.
		where = append(where, `m.id IN (
			SELECT c.media_id FROM downloads d JOIN chapters c ON c.id = d.chapter_id WHERE d.status = 'done')`)
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	dir := "DESC"
	if q.Ascending {
		dir = "ASC"
	}
	var orderJoin, orderSQL string
	switch q.SortBy {
	case "title":
		orderSQL = "ORDER BY m.title COLLATE NOCASE " + dir
	case "library_first":
		orderSQL = "ORDER BY m.added_at IS NULL, m.title COLLATE NOCASE " + dir
	case "last_read_at":
		orderJoin = "LEFT JOIN (SELECT media_id, MAX(updated_at) v FROM reading_progress GROUP BY media_id) rp ON rp.media_id = m.id"
		orderSQL = "ORDER BY rp.v " + dir
	case "latest_chapter_at":
		orderJoin = "LEFT JOIN (SELECT media_id, MAX(uploaded_at) v FROM chapters WHERE source_id IN (SELECT source_id FROM active_sources) GROUP BY media_id) ch ON ch.media_id = m.id"
		orderSQL = "ORDER BY ch.v " + dir
	case "unread_count":
		orderJoin = `LEFT JOIN (
			SELECT c.media_id, COUNT(DISTINCT CASE WHEN c.number > 0 THEN c.number ELSE -c.id END) v FROM chapters c
			WHERE c.source_id IN (SELECT source_id FROM active_sources) AND ` + chapterUnread + `
			GROUP BY c.media_id) uc ON uc.media_id = m.id`
		orderSQL = "ORDER BY uc.v " + dir
	default:
		orderSQL = "ORDER BY m.added_at " + dir
	}
	// Ties break by id so offset paging returns every title once.
	orderSQL += ", m.id " + dir

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM media m"+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count library: %w", err)
	}

	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	pageArgs := append(append([]interface{}{}, args...), limit, q.Offset)
	idSQL := "SELECT m.id FROM media m " + orderJoin + whereSQL + " " + orderSQL + " LIMIT ? OFFSET ?"
	rows, err := s.db.QueryContext(ctx, idSQL, pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("query library: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(ids) == 0 {
		return nil, total, nil
	}

	fetched, err := s.q.ListMediaByIDs(ctx, ids)
	if err != nil {
		return nil, 0, fmt.Errorf("hydrate library page: %w", err)
	}
	byID := make(map[int64]sqlcgen.Medium, len(fetched))
	for _, m := range fetched {
		byID[m.ID] = m
	}
	ordered := make([]sqlcgen.Medium, 0, len(ids))
	for _, id := range ids {
		if m, ok := byID[id]; ok {
			ordered = append(ordered, m)
		}
	}
	return ordered, total, nil
}

// PruneBrowsed deletes titles that were only ever browsed, with their cached covers, so browsing doesn't grow the database for good.
func (s *Syncer) PruneBrowsed(ctx context.Context) (int, error) {
	total := 0
	for {
		ids, err := s.q.PruneBrowsedMedia(ctx)
		if err != nil {
			return total, err
		}
		for _, id := range ids {
			for _, pattern := range []string{"%d.*", "%d-original.*", "%d-w*.*"} {
				matches, _ := filepath.Glob(filepath.Join(s.mediaDir, "covers", fmt.Sprintf(pattern, id)))
				for _, p := range matches {
					_ = os.Remove(p)
				}
			}
		}
		total += len(ids)
		if len(ids) == 0 || ctx.Err() != nil {
			return total, nil
		}
	}
}

// hasAll matches titles linked to every one of ids in table.
func hasAll(table, col string, ids []int64) (string, []any) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	return "m.id IN (SELECT media_id FROM " + table + " WHERE " + col + " IN (" + ph + ") GROUP BY media_id HAVING COUNT(DISTINCT " + col + ") = ?)", append(args, len(ids))
}

type TagCount struct {
	Name  string
	Count int
}

// TitleTags counts the stored titles the content filter shows under each genre or tag, most first; search keeps names containing it.
func (s *Syncer) TitleTags(ctx context.Context, contentType, search string, filterRank, limit int) ([]TagCount, error) {
	// A title never lists a name both as a genre and as a tag, so the two counts add up.
	const shown = `(?1 = '' OR m.content_type = ?1) AND (?2 = '' OR name LIKE '%' || ?2 || '%')
		AND (?3 = 0 OR m.content_block_rank IS NULL OR m.content_block_rank > ?3)`
	rows, err := s.db.QueryContext(ctx, `SELECT name, SUM(n) AS total FROM (
			SELECT g.name, COUNT(*) AS n FROM media_genres mg JOIN genres g ON g.id = mg.genre_id JOIN media m ON m.id = mg.media_id
			WHERE `+shown+` GROUP BY g.id
			UNION ALL
			SELECT t.name, COUNT(*) FROM media_tags mt JOIN tags t ON t.id = mt.tag_id JOIN media m ON m.id = mt.media_id
			WHERE `+shown+` GROUP BY t.id
		) GROUP BY name COLLATE NOCASE ORDER BY total DESC, name LIMIT ?4`, contentType, strings.TrimSpace(search), filterRank, limit)
	if err != nil {
		return nil, fmt.Errorf("count tags: %w", err)
	}
	defer rows.Close()
	var out []TagCount
	for rows.Next() {
		var c TagCount
		if err := rows.Scan(&c.Name, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
