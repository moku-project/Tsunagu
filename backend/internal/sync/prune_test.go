package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

func TestPruneBrowsedKeepsAnythingUsed(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	old := "datetime('now', '-60 days')"
	if _, err := conn.Exec(`
		INSERT INTO media (id, external_id, content_type, title, added_at, updated_at) VALUES
			(1, 'lib', 'manga', 'In library', CURRENT_TIMESTAMP, ` + old + `),
			(2, 'fresh', 'manga', 'Browsed recently', NULL, CURRENT_TIMESTAMP),
			(3, 'read', 'manga', 'Browsed and read', NULL, ` + old + `),
			(4, 'stale', 'manga', 'Only browsed', NULL, ` + old + `),
			(5, 'local:manga/x', 'manga', 'Local', NULL, ` + old + `),
			(6, 'kept-files', 'manga', 'Downloads cleared, files kept', NULL, ` + old + `),
			(7, 'auto-matched', 'manga', 'Matched by the MangaBaka import', NULL, ` + old + `),
			(8, 'locked', 'manga', 'MangaBaka match picked by hand', NULL, ` + old + `);
		INSERT INTO metadata_links (media_id, provider, provider_id, provider_url, confidence, locked) VALUES
			(7, 'mangabaka', '1', 'u', 0.95, 0),
			(8, 'mangabaka', '2', 'u', 1, 1);
		INSERT INTO media_sources (id, media_id, kind, package_name, external_id) VALUES (3, 3, 'extension', 'p', 'read');
		INSERT INTO chapters (id, media_id, source_id, external_id, source_order) VALUES (1, 3, 3, 'c1', 1);
		INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (3, 1, 0.5, 0);
		INSERT INTO media_sources (id, media_id, kind, package_name, external_id) VALUES (6, 6, 'extension', 'p', 'kept-files');
		INSERT INTO chapters (id, media_id, source_id, external_id, source_order) VALUES (2, 6, 6, 'c1', 1);
		INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (2, 1, '/dl/001.jpg');
	`); err != nil {
		t.Fatal(err)
	}
	covers := filepath.Join(dir, "covers")
	if err := os.MkdirAll(covers, 0o755); err != nil {
		t.Fatal(err)
	}
	cover := filepath.Join(covers, "4.jpg")
	if err := os.WriteFile(cover, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := New(conn, sqlcgen.New(conn), dir, dir)
	n, err := s.PruneBrowsed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("pruned %d titles, want 2", n)
	}
	var left []int64
	rows, err := conn.Query(`SELECT id FROM media ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		_ = rows.Scan(&id)
		left = append(left, id)
	}
	rows.Close()
	if fmt.Sprint(left) != "[1 2 3 5 6 8]" {
		t.Fatalf("left %v, want 1, 2, 3, 5, 6 and 8", left)
	}
	if _, err := os.Stat(cover); !os.IsNotExist(err) {
		t.Fatalf("cover of the pruned title still on disk")
	}
}
