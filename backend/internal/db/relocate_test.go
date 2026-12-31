package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRebaseLocalPathsFollowsMovedDataDir(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "OLD-UUID", "Library", "Application Support", "Backend")
	newDir := filepath.Join(root, "NEW-UUID", "Library", "Application Support", "Backend")
	page := filepath.Join(newDir, "downloads", "1", "001.jpg")
	archive := filepath.Join(newDir, "downloads", "2.cbz")
	for _, f := range []string{page, archive} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := Open(filepath.Join(newDir, "tsunagu.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO media (id, external_id, content_type, title) VALUES (1, 'm', 'manga', 'M')`)
	exec(`INSERT INTO media_sources (id, media_id, external_id) VALUES (1, 1, 'm')`)
	exec(`INSERT INTO chapters (id, media_id, source_id, external_id) VALUES (1, 1, 1, 'c1'), (2, 1, 1, 'c2'), (3, 1, 1, 'c3')`)
	exec(`INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (1, 1, ?), (2, 1, ?), (3, 1, ?)`,
		filepath.Join(oldDir, "downloads", "1", "001.jpg"),
		"zip://"+filepath.Join(oldDir, "downloads", "2.cbz")+"!001.jpg",
		filepath.Join(oldDir, "downloads", "gone.jpg"))

	moved, err := RebaseLocalPaths(ctx, conn, newDir)
	if err != nil {
		t.Fatal(err)
	}
	if moved != 2 {
		t.Fatalf("moved %d paths, want 2", moved)
	}
	want := map[int]string{
		1: page,
		2: "zip://" + archive + "!001.jpg",
		3: filepath.Join(oldDir, "downloads", "gone.jpg"),
	}
	for id, path := range want {
		var got string
		if err := conn.QueryRowContext(ctx, `SELECT local_path FROM manga_pages WHERE chapter_id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != path {
			t.Errorf("chapter %d: %q, want %q", id, got, path)
		}
	}
	if again, err := RebaseLocalPaths(ctx, conn, newDir); err != nil || again != 0 {
		t.Fatalf("second run moved %d (%v), want 0", again, err)
	}
}
