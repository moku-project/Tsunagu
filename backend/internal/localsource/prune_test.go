package localsource_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
)

func pruneFixture(t *testing.T) (*sql.DB, *localsource.Scanner, string) {
	t.Helper()
	conn, err := tdb.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`
		INSERT INTO media (id, external_id, content_type, title) VALUES (1, 'ext:a', 'manga', 'Downloaded');
		INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id) VALUES (1, 1, 1, 'c1'), (2, 1, 1, 'c2');
	`); err != nil {
		t.Fatal(err)
	}
	mediaDir := t.TempDir()
	return conn, localsource.New(sqlcgen.New(conn), mediaDir), mediaDir
}

func pageRows(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM manga_pages`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Downloaded chapters share manga_pages. A library scan used to delete the
// rows of every download whose drive wasn't mounted at the time.
func TestScanLeavesRowsOutsideTheLibraryAlone(t *testing.T) {
	conn, s, mediaDir := pruneFixture(t)
	if err := os.MkdirAll(filepath.Join(mediaDir, "local"), 0o755); err != nil {
		t.Fatal(err)
	}
	unmounted := filepath.Join(t.TempDir(), "gone", "manga", "Ext", "T", "Ch1", "001.jpg")
	if _, err := conn.Exec(`INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (1, 1, ?), (2, 1, ?)`,
		unmounted, localsource.ZipPagePath(filepath.Join(filepath.Dir(unmounted), "x.cbz"), "001.jpg")); err != nil {
		t.Fatal(err)
	}
	res, err := s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.RowsPruned != 0 || pageRows(t, conn) != 2 {
		t.Fatalf("pruned %d rows of downloads outside the library", res.RowsPruned)
	}
}

// With the library folder missing (an unplugged drive) nothing is pruned.
func TestScanSkipsPruneWhenLibraryMissing(t *testing.T) {
	conn, s, mediaDir := pruneFixture(t)
	missing := filepath.Join(mediaDir, "local", "manga", "T", "Ch1", "001.jpg")
	if _, err := conn.Exec(`INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (1, 1, ?)`, missing); err != nil {
		t.Fatal(err)
	}
	if res, err := s.Scan(context.Background()); err != nil || res.RowsPruned != 0 {
		t.Fatalf("Scan = %+v, %v; want nothing pruned", res, err)
	}
	if pageRows(t, conn) != 1 {
		t.Fatal("row pruned while the library folder was missing")
	}
}

// Rows inside the library are still pruned when their file is gone, but an
// archive that can't be read keeps its rows.
func TestScanPrunesOnlyMissingFiles(t *testing.T) {
	conn, s, mediaDir := pruneFixture(t)
	lib := filepath.Join(mediaDir, "local")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(lib, "corrupt.cbz")
	if err := os.WriteFile(corrupt, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (1, 1, ?), (2, 1, ?)`,
		filepath.Join(lib, "deleted.jpg"), localsource.ZipPagePath(corrupt, "001.jpg")); err != nil {
		t.Fatal(err)
	}
	res, err := s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.RowsPruned != 1 || pageRows(t, conn) != 1 {
		t.Fatalf("pruned %d rows, want only the deleted file's", res.RowsPruned)
	}
}
