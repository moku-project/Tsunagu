package sync

import (
	"context"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

// Switching a title to another source carries what was read onto the new source's matching chapters,
// as a migration always did, without overwriting progress the new source already has.
func TestSwitchingSourceCarriesReadState(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO media (id, extension_name, external_id, content_type, title, added_at) VALUES (1, 'A', '/a', 'manga', 'T', CURRENT_TIMESTAMP)`,
		`INSERT INTO media_sources (id, media_id, package_name, external_id, priority) VALUES (1, 1, 'src.a', '/a', 0), (2, 1, 'src.b', '/b', 1)`,
		`INSERT INTO chapters (id, media_id, source_id, external_id, number, bookmarked) VALUES
			(1, 1, 1, '/a/1', 1, 0), (2, 1, 1, '/a/2', 2, 1), (3, 1, 1, '/a/3', 3, 0),
			(11, 1, 2, '/b/1', 1, 0), (12, 1, 2, '/b/2', 2, 0), (13, 1, 2, '/b/3', 3, 0), (14, 1, 2, '/b/4', 4, 0)`,
		`INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (1, 1, 1, 1), (1, 2, 1, 1), (1, 3, 0.4, 0)`,
		// Source b already has its own progress on chapter 3.
		`INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (1, 13, 1, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s := New(conn, sqlcgen.New(conn), dir, dir)
	if _, err := s.SetActiveSource(ctx, 2); err != nil {
		t.Fatal(err)
	}
	read := func(chapter int64) (bool, float64) {
		var done bool
		var p float64
		_ = conn.QueryRowContext(ctx, `SELECT completed, progress FROM reading_progress WHERE chapter_id = ?`, chapter).Scan(&done, &p)
		return done, p
	}
	if done, _ := read(11); !done {
		t.Error("chapter 1 read on a isn't read on b")
	}
	if done, _ := read(12); !done {
		t.Error("chapter 2 read on a isn't read on b")
	}
	if done, p := read(13); !done || p != 1 {
		t.Errorf("b's own progress on chapter 3 was overwritten: %v %v", done, p)
	}
	if done, p := read(14); done || p != 0 {
		t.Errorf("chapter 4, which a doesn't have, got progress: %v %v", done, p)
	}
	var bookmarked bool
	if err := conn.QueryRowContext(ctx, `SELECT bookmarked FROM chapters WHERE id = 12`).Scan(&bookmarked); err != nil || !bookmarked {
		t.Errorf("bookmark didn't carry over: %v %v", bookmarked, err)
	}
	var visible int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM chapters WHERE media_id = 1 AND source_id = 2 AND source_id IN (SELECT source_id FROM active_sources)`).Scan(&visible); err != nil || visible != 4 {
		t.Errorf("chapter list after switching: %d of b's chapters, want 4 (%v)", visible, err)
	}
}
