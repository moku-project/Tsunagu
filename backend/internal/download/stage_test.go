package download

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

func stageFixture(t *testing.T) (*Manager, *sql.DB, string) {
	t.Helper()
	tmp := t.TempDir()
	conn, err := db.Open(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	mustExec(t, conn, `
		INSERT INTO repositories (id, index_url) VALUES (1, 'https://repo.example/index.min.json');
		INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url) VALUES (1, 1, 'ext', 'Ext', '1', 'manga', 'en', '');
		INSERT INTO media (id, extension_id, external_id, content_type, title) VALUES (1, 1, 'm', 'manga', 'Title');
		INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id, title, number) VALUES (1, 1, 1, 'c1', 'One', 1);
	`)
	root := filepath.Join(tmp, "dl")
	return &Manager{q: sqlcgen.New(conn), mediaDir: root, downloadsDir: root}, conn, root
}

// A failed or cancelled job ran discardPartial, which removed the chapter's
// whole folder and its page rows, so a failed re-download deleted the copy
// that was already there. Now only the staging folder goes.
func TestDiscardPartialKeepsExistingCopy(t *testing.T) {
	m, conn, _ := stageFixture(t)
	dctx, err := m.q.GetChapterDownloadContext(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	dir := m.buildChapterDir(dctx)
	good := filepath.Join(dir, "001.jpg")
	writeFile(t, good, "good")
	mustExec(t, conn, `INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (1, 1, ?)`, good)
	writeFile(t, filepath.Join(stagingDir(dir), "001.jpg"), "half")
	writeFile(t, dir+".cbz.part", "half")

	m.discardPartial(1)

	if b, err := os.ReadFile(good); err != nil || string(b) != "good" {
		t.Fatalf("existing copy lost: %q %v", b, err)
	}
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM manga_pages WHERE chapter_id = 1`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("page rows = %d (%v), want 1", n, err)
	}
	for _, p := range []string{stagingDir(dir), dir + ".cbz.part"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind", p)
		}
	}
}

func TestCommitStageReplacesLeftovers(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "Chapter 1")
	writeFile(t, filepath.Join(dir, "stale.jpg"), "old")
	stage, err := newStage(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(stage, "001.jpg"), "new")
	if err := commitStage(stage, dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "001.jpg")); string(b) != "new" {
		t.Fatal("new page not in place")
	}
	if _, err := os.Stat(filepath.Join(dir, "stale.jpg")); !os.IsNotExist(err) {
		t.Fatal("leftover kept")
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("staging dir kept")
	}
}

// A chapter with files on record but no download history (the queue was
// cleared) could be queued again, and a failure then deleted the files.
func TestEnqueueRefusesChapterWithFiles(t *testing.T) {
	m, conn, root := stageFixture(t)
	mustExec(t, conn, `INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (1, 1, ?)`, filepath.Join(root, "x.jpg"))
	if _, err := m.q.EnqueueDownload(context.Background(), 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("chapter with files queued: %v", err)
	}
	has, err := m.hasLocalContent(context.Background(), 1, "manga")
	if err != nil || !has {
		t.Fatalf("hasLocalContent = %v, %v", has, err)
	}
}
