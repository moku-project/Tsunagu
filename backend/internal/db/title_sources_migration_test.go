package db

import (
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// openAt builds a database migrated up to (and including) the named migration.
func openAt(t *testing.T, path, last string) *sql.DB {
	t.Helper()
	conn, err := sql.Open(driverName, path+dsnPragmas)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	saved := migrations
	t.Cleanup(func() { migrations = saved })
	var upTo []struct {
		name string
		sql  string
	}
	for _, m := range saved {
		if m.name <= last {
			upTo = append(upTo, m)
		}
	}
	migrations = upTo
	if err := migrate(conn); err != nil {
		t.Fatal(err)
	}
	migrations = saved
	return conn
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	if err := db.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func TestTitleSourcesMigrationKeepsEverything(t *testing.T) {
	db := openAt(t, filepath.Join(t.TempDir(), "t.db"), "0025_reading_history.sql")
	mustExec(t, db, `INSERT INTO repositories (id, index_url) VALUES (1, 'https://r/index.min.json')`)
	mustExec(t, db, `INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed)
		VALUES (1, 1, 'eu.kanade.a', 'Source A', '1', 'manga', 'en', 'https://r/a.apk', 1)`)
	// A source title in the library with progress, a bookmark and a finished download.
	mustExec(t, db, `INSERT INTO media (id, extension_id, extension_name, external_id, content_type, title, added_at)
		VALUES (1, 1, 'Source A', '/t/1', 'manga', 'Title One', CURRENT_TIMESTAMP)`)
	mustExec(t, db, `INSERT INTO chapters (id, media_id, external_id, title, number, source_order, bookmarked)
		VALUES (10, 1, '/c/1', 'Ch 1', 1, 0, 0), (11, 1, '/c/2', 'Ch 2', 2, 1, 1)`)
	mustExec(t, db, `INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (1, 10, 1, 1)`)
	mustExec(t, db, `INSERT INTO downloads (chapter_id, status) VALUES (11, 'done')`)
	// A local title, a title whose extension was removed, and a tracker-import stub.
	mustExec(t, db, `INSERT INTO media (id, extension_id, extension_name, external_id, content_type, title)
		VALUES (2, NULL, 'Local', 'local:Series', 'manga', 'Local Series')`)
	mustExec(t, db, `INSERT INTO chapters (id, media_id, external_id, number) VALUES (20, 2, 'Vol 1', 1)`)
	mustExec(t, db, `INSERT INTO media (id, extension_id, extension_name, external_id, content_type, title, extension_removed_at)
		VALUES (3, NULL, 'Gone', '/t/3', 'manga', 'Orphan', CURRENT_TIMESTAMP)`)
	mustExec(t, db, `INSERT INTO chapters (id, media_id, external_id, number) VALUES (30, 3, '/c/30', 1)`)
	mustExec(t, db, `INSERT INTO media (id, extension_id, extension_name, external_id, content_type, title)
		VALUES (4, NULL, 'AniList', 'anilist:5', 'manga', 'Stub')`)

	if err := migrate(db); err != nil {
		t.Fatal(err)
	}

	if n := scalar[int](t, db, `SELECT COUNT(*) FROM chapters`); n != 4 {
		t.Fatalf("chapters after migration = %d, want 4", n)
	}
	if n := scalar[int](t, db, `SELECT COUNT(*) FROM chapters c JOIN media_sources s ON s.id = c.source_id AND s.media_id = c.media_id`); n != 4 {
		t.Fatalf("chapters on their title's source = %d, want 4", n)
	}
	if k := scalar[string](t, db, `SELECT kind FROM media_sources WHERE media_id = 2`); k != "local" {
		t.Errorf("local title's source kind = %q", k)
	}
	if p := scalar[string](t, db, `SELECT package_name FROM media_sources WHERE media_id = 1`); p != "eu.kanade.a" {
		t.Errorf("source package = %q", p)
	}
	if n := scalar[int](t, db, `SELECT COUNT(*) FROM media_sources WHERE media_id = 4`); n != 0 {
		t.Errorf("stub got %d sources, want none", n)
	}
	if n := scalar[int](t, db, `SELECT COUNT(*) FROM media_sources WHERE media_id = 3 AND extension_removed_at IS NOT NULL`); n != 1 {
		t.Errorf("orphan's source lost its removed mark")
	}
	if k := scalar[string](t, db, `SELECT sync_key FROM media WHERE id = 1`); k != "eu.kanade.a\x1f/t/1" {
		t.Errorf("sync key = %q", k)
	}
	if k := scalar[string](t, db, `SELECT key FROM sync_chapter_keys WHERE chapter_id = 10`); k != "eu.kanade.a\x1f/t/1\x1f/c/1" {
		t.Errorf("chapter key changed: %q", k)
	}
	if n := scalar[int](t, db, `SELECT COUNT(*) FROM reading_progress WHERE chapter_id = 10 AND completed`); n != 1 {
		t.Errorf("progress lost")
	}
	if n := scalar[int](t, db, `SELECT COUNT(*) FROM downloads WHERE chapter_id = 11`); n != 1 {
		t.Errorf("download lost")
	}
	if !scalar[bool](t, db, `SELECT bookmarked FROM chapters WHERE id = 11`) {
		t.Errorf("bookmark lost")
	}
	// Foreign keys are back on: deleting the title still cascades to its chapters and sources.
	mustExec(t, db, `DELETE FROM downloads`)
	mustExec(t, db, `DELETE FROM media WHERE id = 1`)
	if n := scalar[int](t, db, `SELECT COUNT(*) FROM chapters WHERE media_id = 1`); n != 0 {
		t.Errorf("chapters survived their title: foreign keys not re-enabled")
	}
}

func TestTitleSourcesKeepReadingStatePerChapter(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mustExec(t, db, `INSERT INTO media (id, extension_name, external_id, content_type, title) VALUES (1, 'A', '/t', 'manga', 'T')`)
	mustExec(t, db, `INSERT INTO media_sources (id, media_id, package_name, external_id, priority) VALUES (1, 1, 'a', '/t', 0), (2, 1, 'b', '/x', 1)`)
	mustExec(t, db, `INSERT INTO chapters (id, media_id, source_id, external_id, number) VALUES (1, 1, 1, '/c5', 5), (2, 1, 2, '/b5', 5)`)
	// Sources number chapters their own way: chapter 5 on one isn't chapter 5 on another.
	mustExec(t, db, `INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (1, 2, 1, 1)`)
	mustExec(t, db, `UPDATE chapters SET bookmarked = 1 WHERE id = 2`)
	if n := scalar[int](t, db, `SELECT COUNT(*) FROM reading_progress WHERE chapter_id = 1`); n != 0 {
		t.Fatal("reading a chapter on one source marked another source's chapter read")
	}
	if scalar[bool](t, db, `SELECT bookmarked FROM chapters WHERE id = 1`) {
		t.Fatal("a bookmark on one source reached another source's chapter")
	}
}

// TestTitleSourcesMigrationOnCopy migrates a copy of a real database: TSUNAGU_MIGRATE_COPY=/path/to/tsunagu.db.
func TestTitleSourcesMigrationOnCopy(t *testing.T) {
	src := os.Getenv("TSUNAGU_MIGRATE_COPY")
	if src == "" {
		t.Skip("set TSUNAGU_MIGRATE_COPY to migrate a copy of a real database")
	}
	dst := filepath.Join(t.TempDir(), "copy.db")
	for _, sfx := range []string{"", "-wal", "-shm"} {
		in, err := os.Open(src + sfx)
		if err != nil {
			if sfx == "" {
				t.Fatal(err)
			}
			continue
		}
		out, _ := os.Create(dst + sfx)
		_, _ = io.Copy(out, in)
		in.Close()
		out.Close()
	}
	before, _ := sql.Open(driverName, dst+dsnPragmas)
	counts := func(db *sql.DB) [4]int {
		return [4]int{
			scalar[int](t, db, `SELECT COUNT(*) FROM media`),
			scalar[int](t, db, `SELECT COUNT(*) FROM chapters`),
			scalar[int](t, db, `SELECT COUNT(*) FROM reading_progress`),
			scalar[int](t, db, `SELECT COUNT(*) FROM downloads`),
		}
	}
	was := counts(before)
	before.Close()
	db, err := Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := counts(db)
	t.Logf("media, chapters, progress, downloads: before %v after %v", was, now)
	if was != now {
		t.Fatalf("row counts changed: before %v after %v", was, now)
	}
	if n := scalar[int](t, db, `SELECT COUNT(*) FROM chapters c LEFT JOIN media_sources s ON s.id = c.source_id WHERE s.media_id IS NOT c.media_id`); n != 0 {
		t.Fatalf("%d chapters not on a source of their title", n)
	}
	t.Logf("sources: %d, titles with a sync key: %d", scalar[int](t, db, `SELECT COUNT(*) FROM media_sources`),
		scalar[int](t, db, `SELECT COUNT(*) FROM media WHERE sync_key IS NOT NULL`))
}
