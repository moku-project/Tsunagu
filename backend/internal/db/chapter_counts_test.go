package db

import (
	"context"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db/sqlcgen"
)

func TestScanlatorCopiesCountAsOneChapter(t *testing.T) {
	conn, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	// Chapters 1 and 2 come from two scanlators each, plus one unnumbered extra; only group A's chapter 1 is read.
	if _, err := conn.Exec(`
		INSERT INTO media (id, external_id, content_type, title, added_at) VALUES (1, 'm', 'manga', 'T', CURRENT_TIMESTAMP);
		INSERT INTO media_sources (id, media_id, kind, package_name, external_id, priority) VALUES (1, 1, 'extension', 'p', 'm', 0);
		INSERT INTO chapters (id, media_id, source_id, external_id, number, scanlator, source_order) VALUES
			(1, 1, 1, 'a1', 1, 'A', 1), (2, 1, 1, 'b1', 1, 'B', 2),
			(3, 1, 1, 'a2', 2, 'A', 3), (4, 1, 1, 'b2', 2, 'B', 4),
			(5, 1, 1, 'x',  0, 'A', 5);
		INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (1, 1, 1, 1);
	`); err != nil {
		t.Fatal(err)
	}
	q, ctx := sqlcgen.New(conn), context.Background()

	total, err := q.CountChaptersByMediaIDs(ctx, []int64{1})
	if err != nil || len(total) != 1 || total[0].ChapterCount != 3 {
		t.Fatalf("chapter count = %+v (%v), want 3: chapter 1, chapter 2 and the extra", total, err)
	}
	unread, err := q.CountUnreadChaptersByMediaIDs(ctx, []int64{1})
	if err != nil || len(unread) != 1 || unread[0].UnreadCount != 2 {
		t.Fatalf("unread = %+v (%v), want 2: B's chapter 1 is covered by A's", unread, err)
	}
	next, err := q.NextUnreadChapterByMediaIDs(ctx, []int64{1})
	if err != nil || len(next) != 1 || next[0].ID != 3 {
		t.Fatalf("next unread = %+v (%v), want chapter 2 (id 3), not B's copy of chapter 1", next, err)
	}

	if _, err := conn.Exec(`INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (1, 4, 1, 1), (1, 5, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	unread, err = q.CountUnreadChaptersByMediaIDs(ctx, []int64{1})
	if err != nil || len(unread) != 0 {
		t.Fatalf("unread = %+v (%v), want none once every chapter number has a read copy", unread, err)
	}
}
