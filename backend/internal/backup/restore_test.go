package backup

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/dbtest"
	"tsunagu/backend/internal/mokusync"
)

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

// pcDatabase builds a desktop-like server: two extensions, a library, downloads, Windows paths, a sync identity.
func pcDatabase(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "pc.db")
	db, err := tdb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mustExec(t, db, `INSERT INTO repositories (id, index_url) VALUES (1, 'https://pc.example/index.json')`)
	mustExec(t, db, `INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, jar_path, installed)
		VALUES (1, 1, 'eu.kanade.alpha', 'Alpha', '1', 'manga', 'en', 'a.apk', 'C:\Users\rin\jars\alpha.jar', TRUE),
		       (2, 1, 'eu.kanade.beta', 'Beta', '1', 'manga', 'en', 'b.apk', 'C:\Users\rin\jars\beta.jar', TRUE)`)
	mustExec(t, db, `INSERT INTO media (id, extension_id, extension_name, external_id, content_type, title, cover_local_path, added_at)
		VALUES (10, 1, 'Alpha', '/m/1', 'manga', 'Only On PC Source', 'C:\covers\10.jpg', CURRENT_TIMESTAMP),
		       (11, 2, 'Beta', '/m/2', 'manga', 'Shared Source', 'C:\covers\11.jpg', CURRENT_TIMESTAMP)`)
	mustExec(t, db, `INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id, number) VALUES (100, 11, 11, '/c/1', 1)`)
	if err := dbtest.AttachMissingSources(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (100, 1, 'C:\dl\p1.jpg')`)
	mustExec(t, db, `INSERT INTO downloads (chapter_id, status) VALUES (100, 'done')`)
	mustExec(t, db, `INSERT INTO app_settings (key, value) VALUES ('downloads_dir', 'C:\Users\rin\Downloads'), ('auth_password_hash', 'pc-hash')`)
	if e, err := mokusync.Open(context.Background(), db); err != nil || e.Node() == "" {
		t.Fatalf("pc sync identity: %v", err)
	}
	mustExec(t, db, `INSERT OR REPLACE INTO sync_meta (key, value) VALUES ('name', 'Rin PC')`)
	return path
}

// phoneDatabase builds the device being restored onto, with its own extension IDs, settings and identity.
func phoneDatabase(t *testing.T, path string) (node string) {
	t.Helper()
	db, err := tdb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mustExec(t, db, `INSERT INTO repositories (id, index_url) VALUES (5, 'https://phone.example/index.json')`)
	mustExec(t, db, `INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed)
		VALUES (7, 5, 'eu.kanade.beta', 'Beta', '2', 'manga', 'en', 'b.apk', TRUE)`)
	mustExec(t, db, `INSERT INTO media (id, extension_id, external_id, content_type, title, added_at) VALUES (1, 7, '/old', 'manga', 'Old Phone Title', CURRENT_TIMESTAMP)`)
	if err := dbtest.AttachMissingSources(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO app_settings (key, value) VALUES ('downloads_dir', '/storage/emulated/0/Moku'), ('server_name', 'Phone')`)
	e, err := mokusync.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT OR REPLACE INTO sync_meta (key, value) VALUES ('name', 'Rin Phone')`)
	return e.Node()
}

func TestRestoreSnapshotOntoAnotherDevice(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	pc, err := tdb.Open(pcDatabase(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := CreateSnapshot(ctx, pc, filepath.Join(dir, "pc-backups"))
	pcNode := scalar[string](t, pc, `SELECT value FROM sync_meta WHERE key = 'node'`)
	pc.Close()
	if err != nil {
		t.Fatal(err)
	}

	phonePath := filepath.Join(dir, "phone", "tsunagu.db")
	phoneNode := phoneDatabase(t, phonePath)
	backups := filepath.Join(dir, "phone", "backups")

	f, _ := os.Open(snap.Path)
	if err := Stage(ctx, phonePath, f); err != nil {
		t.Fatal(err)
	}
	f.Close()
	restored, err := ApplyPending(ctx, phonePath, backups)
	if err != nil || !restored {
		t.Fatalf("apply: %v, %v", restored, err)
	}

	db, err := tdb.Open(phonePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// The PC's library came over; the phone's old one is gone (it's in the pre-restore copy).
	if n := scalar[int](t, db, `SELECT count(*) FROM media WHERE title = 'Old Phone Title'`); n != 0 {
		t.Error("old phone library still there")
	}
	// Titles follow the phone's own extension IDs; one whose extension the phone lacks has none.
	if id := scalar[sql.NullInt64](t, db, `SELECT extension_id FROM media WHERE title = 'Shared Source'`); !id.Valid || id.Int64 != 7 {
		t.Errorf("shared title extension_id = %v, want the phone's 7", id)
	}
	// One whose extension the phone lacks keeps it, listed but not installed, so it stays in sync and can be
	// installed; nothing from the PC's install (its jar) comes along.
	if v := scalar[string](t, db, `SELECT e.package_name || ':' || e.installed || ':' || coalesce(e.jar_path, '')
		FROM media m JOIN extensions e ON e.id = m.extension_id WHERE m.title = 'Only On PC Source'`); v != "eu.kanade.alpha:0:" {
		t.Errorf("missing extension = %q, want it listed, uninstalled, without a jar", v)
	}
	// The phone kept its settings, extensions and repositories; nothing from Windows leaked in.
	if v := scalar[string](t, db, `SELECT value FROM app_settings WHERE key = 'downloads_dir'`); v != "/storage/emulated/0/Moku" {
		t.Errorf("downloads_dir = %q", v)
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM app_settings WHERE key = 'auth_password_hash'`); n != 0 {
		t.Error("the PC's password came over")
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM extensions WHERE jar_path LIKE 'C:%'`); n != 0 {
		t.Error("the PC's extensions came over")
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM repositories`); n != 2 {
		t.Errorf("repositories = %d, want the phone's plus the one the missing extension comes from", n)
	}
	if v := scalar[int](t, db, `SELECT installed FROM extensions WHERE package_name = 'eu.kanade.beta'`); v != 1 {
		t.Error("the phone's own installed extension changed")
	}
	// Files that stayed on the PC are forgotten.
	if n := scalar[int](t, db, `SELECT count(*) FROM downloads`); n != 0 {
		t.Error("downloads came over")
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM media WHERE cover_local_path IS NOT NULL`); n != 0 {
		t.Error("local cover paths came over")
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM manga_pages WHERE local_path IS NOT NULL`); n != 0 {
		t.Error("local page paths came over")
	}
	// A fresh sync identity that owns the restored library, under the phone's name.
	if n := scalar[int](t, db, `SELECT count(*) FROM sync_meta WHERE key <> 'name'`); n != 0 {
		t.Error("sync state came over")
	}
	e, err := mokusync.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if e.Node() == pcNode || e.Node() == phoneNode || e.Node() == "" {
		t.Errorf("sync node %q (pc %q, phone %q): want a fresh one", e.Node(), pcNode, phoneNode)
	}
	if e.Name() != "Rin Phone" {
		t.Errorf("device name %q", e.Name())
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM sync_dirty WHERE kind = 'library'`); n != 2 {
		t.Errorf("restored library queued for sync: %d titles, want 2", n)
	}

	// The database it replaced is kept.
	matches, _ := filepath.Glob(filepath.Join(backups, "pre-restore-*.db"))
	if len(matches) != 1 {
		t.Fatalf("pre-restore copies: %v", matches)
	}
	old, _ := tdb.Open(matches[0])
	defer old.Close()
	if n := scalar[int](t, old, `SELECT count(*) FROM media WHERE title = 'Old Phone Title'`); n != 1 {
		t.Error("pre-restore copy lacks the old library")
	}
	if _, err := os.Stat(PendingPath(phonePath)); !os.IsNotExist(err) {
		t.Error("staged restore left behind")
	}
}

func TestStageRejectsWhatIsntATsunaguDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tsunagu.db")

	// The phone app's own library database: SQLite, but not Tsunagu's.
	phoneApp := filepath.Join(dir, "moku_local_library.db")
	other, _ := tdb.OpenRaw(phoneApp)
	mustExec(t, other, `CREATE TABLE library_media (id INTEGER PRIMARY KEY)`)
	mustExec(t, other, `CREATE TABLE folders (id INTEGER PRIMARY KEY)`)
	other.Close()

	newer := filepath.Join(dir, "newer.db")
	n, _ := tdb.Open(newer)
	mustExec(t, n, `INSERT INTO schema_migrations (name) VALUES ('9999_from_the_future.sql')`)
	n.Close()

	cases := map[string]struct {
		src  string
		want error
	}{
		"phone app database": {phoneApp, ErrNotTsunagu},
		"newer tsunagu":      {newer, ErrNewer},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f, _ := os.Open(c.src)
			defer f.Close()
			if err := Stage(ctx, dbPath, f); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if _, err := os.Stat(PendingPath(dbPath)); !os.IsNotExist(err) {
				t.Fatal("rejected file was staged")
			}
		})
	}
	t.Run("not sqlite", func(t *testing.T) {
		if err := Stage(ctx, dbPath, strings.NewReader("PK\x03\x04 a zip")); err == nil {
			t.Fatal("staged a zip")
		}
	})
}

func TestFailedRestoreKeepsTheDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tsunagu.db")
	phoneDatabase(t, dbPath)
	// A staged file that rots before the restart.
	_ = os.WriteFile(PendingPath(dbPath), []byte("not a database"), 0o644)

	if restored, err := ApplyPending(ctx, dbPath, filepath.Join(dir, "backups")); err == nil || restored {
		t.Fatalf("got %v, %v; want a failure", restored, err)
	}
	db, _ := tdb.Open(dbPath)
	defer db.Close()
	if n := scalar[int](t, db, `SELECT count(*) FROM media WHERE title = 'Old Phone Title'`); n != 1 {
		t.Error("database changed after a failed restore")
	}
	if _, err := os.Stat(PendingPath(dbPath) + ".failed"); err != nil {
		t.Error("failed snapshot not set aside; it would be retried on every start")
	}
}
