package download

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
)

func TestMigrateMangaFormatConvertsAllChapters(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "media")

	const numChapters = 5
	const pagesPerChapter = 3

	conn, err := db.Open(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if _, err := conn.Exec(`INSERT INTO media (id, external_id, content_type, title) VALUES (1, 'ext:a', 'manga', 'TitleA')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO media_sources (id, media_id, external_id) VALUES (1, 1, 'ext:a')`); err != nil {
		t.Fatal(err)
	}

	for c := 1; c <= numChapters; c++ {
		if _, err := conn.Exec(`INSERT INTO chapters (id, media_id, source_id, external_id) VALUES (?, 1, 1, ?)`, c, "ch"+string(rune('0'+c))); err != nil {
			t.Fatal(err)
		}
		for p := 1; p <= pagesPerChapter; p++ {
			path := filepath.Join(root, "manga", "ExtA", "TitleA", "Ch"+string(rune('0'+c)), string(rune('0'+p))+".jpg")
			writeFile(t, path, "page-data")
			if _, err := conn.Exec(`INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (?, ?, ?)`, c, p, path); err != nil {
				t.Fatal(err)
			}
		}
	}

	q := sqlcgen.New(conn)
	m := &Manager{q: q, mediaDir: root, downloadsDir: root}

	res, err := m.MigrateMangaFormat(context.Background(), "cbz")
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if res.ChaptersMigrated != numChapters {
		t.Fatalf("chaptersMigrated = %d, want %d (failed=%d alreadyTarget=%d)", res.ChaptersMigrated, numChapters, res.ChaptersFailed, res.ChaptersAlreadyTarget)
	}
	if res.PagesMigrated != numChapters*pagesPerChapter {
		t.Fatalf("pagesMigrated = %d, want %d", res.PagesMigrated, numChapters*pagesPerChapter)
	}
	if res.ChaptersFailed != 0 {
		t.Fatalf("chaptersFailed = %d, want 0", res.ChaptersFailed)
	}

	pages, err := q.ListAllMangaPagePaths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != numChapters*pagesPerChapter {
		t.Fatalf("got %d page rows after migration, want %d", len(pages), numChapters*pagesPerChapter)
	}
	for _, p := range pages {
		archivePath, _, ok := localsource.ParseZipPagePath(p.LocalPath.String)
		if !ok {
			t.Fatalf("chapter %d page %d not archived: %q", p.ChapterID, p.PageNumber, p.LocalPath.String)
		}
		if _, err := os.Stat(archivePath); err != nil {
			t.Fatalf("archive %q missing: %v", archivePath, err)
		}
	}

	// Migrating again with the same target should be a no-op (everything
	// already at target), not a re-migration.
	res2, err := m.MigrateMangaFormat(context.Background(), "cbz")
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if res2.ChaptersMigrated != 0 || res2.ChaptersAlreadyTarget != numChapters {
		t.Fatalf("second migrate = %+v, want 0 migrated / %d already-target", res2, numChapters)
	}
}

func newFormatTestManager(t *testing.T, root string) (*Manager, *sql.DB) {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &Manager{q: sqlcgen.New(conn), mediaDir: root, downloadsDir: root}, conn
}

func mustExec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// The local source's page rows point straight at the user's library. With the
// default layout that library ({media}/local) sits inside the downloads folder
// ({media}), so a migration that walked every page row repacked the user's own
// images into CBZs and deleted the originals.
func TestMigrateMangaFormatLeavesLocalSourceAlone(t *testing.T) {
	root := t.TempDir()
	m, conn := newFormatTestManager(t, root)

	mustExec(t, conn, `INSERT INTO media (id, external_id, content_type, title, extension_name) VALUES (1, 'local:manga/Mine', 'manga', 'Mine', 'Local')`)
	mustExec(t, conn, `INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id) VALUES (1, 1, 1, 'local:manga/Mine/Ch1')`)
	var libPages []string
	for p := 1; p <= 3; p++ {
		path := filepath.Join(root, "local", "manga", "Mine", "Ch1", fmt.Sprintf("%d.jpg", p))
		writeFile(t, path, "mine")
		libPages = append(libPages, path)
		mustExec(t, conn, `INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (1, ?, ?)`, p, path)
	}

	// A source title whose rows point outside the downloads folder (the user
	// pointed them at their own files) must not be touched either.
	mustExec(t, conn, `INSERT INTO media (id, external_id, content_type, title) VALUES (2, 'ext:b', 'manga', 'B')`)
	mustExec(t, conn, `INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id) VALUES (2, 2, 2, 'b1')`)
	outside := filepath.Join(t.TempDir(), "elsewhere", "1.jpg")
	writeFile(t, outside, "elsewhere")
	mustExec(t, conn, `INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (2, 1, ?)`, outside)

	res, err := m.MigrateMangaFormat(context.Background(), "cbz")
	if err != nil {
		t.Fatal(err)
	}
	if res.ChaptersMigrated != 0 || res.ChaptersFailed != 0 {
		t.Fatalf("result = %+v, want nothing migrated", res)
	}
	for _, p := range append(libPages, outside) {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("library file %s was removed: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "local", "manga", "Mine", "Ch1.cbz")); !os.IsNotExist(err) {
		t.Fatalf("a CBZ was written into the user's library (stat err %v)", err)
	}
	var got string
	if err := conn.QueryRow(`SELECT local_path FROM manga_pages WHERE chapter_id = 1 AND page_number = 1`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != libPages[0] {
		t.Fatalf("local page row rewritten to %q", got)
	}
}

// A CBZ entry named "../../x" used to be extracted with filepath.Join, writing
// outside the chapter folder.
func TestMigrateMangaFormatRejectsUnsafeEntryNames(t *testing.T) {
	for _, entry := range []string{"../../escaped.jpg", "sub/../../escaped.jpg", "/abs/escaped.jpg", `..\escaped.jpg`, "sub/1.jpg"} {
		t.Run(entry, func(t *testing.T) {
			root := t.TempDir()
			m, conn := newFormatTestManager(t, root)
			archive := filepath.Join(root, "manga", "ExtA", "TitleA", "Ch1.cbz")
			if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(archive)
			if err != nil {
				t.Fatal(err)
			}
			zw := zip.NewWriter(f)
			w, err := zw.Create(entry)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte("evil"))
			zw.Close()
			f.Close()

			mustExec(t, conn, `INSERT INTO media (id, external_id, content_type, title) VALUES (1, 'ext:a', 'manga', 'TitleA')`)
			mustExec(t, conn, `INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id) VALUES (1, 1, 1, 'c1')`)
			mustExec(t, conn, `INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (1, 1, ?)`, localsource.ZipPagePath(archive, entry))

			res, err := m.MigrateMangaFormat(context.Background(), "loose")
			if err != nil {
				t.Fatal(err)
			}
			if res.ChaptersFailed != 1 || res.ChaptersMigrated != 0 {
				t.Fatalf("result = %+v, want the chapter to fail", res)
			}
			var escaped []string
			_ = filepath.WalkDir(filepath.Dir(root), func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && filepath.Base(p) == "escaped.jpg" {
					escaped = append(escaped, p)
				}
				return nil
			})
			if len(escaped) > 0 {
				t.Fatalf("entry was extracted outside the chapter folder: %v", escaped)
			}
			if _, err := os.Stat(archive); err != nil {
				t.Fatalf("archive removed after a failed unpack: %v", err)
			}
		})
	}
}

func TestSafeEntryName(t *testing.T) {
	for name, want := range map[string]bool{
		"001.jpg": true, "page 1.png": true, "a..b.jpg": false,
		"": false, ".": false, "..": false, "../x": false, "x/y": false, `x\y`: false, "/x": false,
	} {
		if got := safeEntryName(name); got != want {
			t.Errorf("safeEntryName(%q) = %v, want %v", name, got, want)
		}
	}
}
