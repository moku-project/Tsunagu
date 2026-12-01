package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	tdb "tsunagu/backend/internal/db"
)

// Restoring a snapshot replaces this server's database with another Tsunagu's, such as moving a PC's library
// to a phone. The library comes over whole; what belongs to the device stays: its settings (paths, password,
// WebUI), its extensions and repositories, and a fresh sync identity. Downloads and cached files are left
// behind, since their files are on the other device.
//
// A database can't be swapped under the open connection, so a restore is staged next to the database and
// applied the next time the server starts, before it opens it.

var (
	ErrNotTsunagu = errors.New("this isn't a Tsunagu database")
	ErrNewer      = errors.New("this database comes from a newer Tsunagu; update this server first")
)

// PendingPath is where a staged restore waits for the next start.
func PendingPath(dbPath string) string { return dbPath + ".restore" }

// Inspect checks that path is a Tsunagu database this build can open and migrate.
func Inspect(ctx context.Context, path string) error {
	conn, err := tdb.OpenRaw(path)
	if err != nil {
		return err
	}
	defer conn.Close()

	var ok string
	if err := conn.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&ok); err != nil {
		return fmt.Errorf("%w (%v)", ErrNotTsunagu, err)
	}
	if ok != "ok" {
		return fmt.Errorf("the database is damaged: %s", ok)
	}
	rows, err := conn.QueryContext(ctx, `SELECT name FROM schema_migrations`)
	if err != nil {
		return ErrNotTsunagu
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if !tdb.KnownMigration(name) {
			return fmt.Errorf("%w (it has %s)", ErrNewer, name)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var media int
	if n == 0 || conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'media'`).Scan(&media) != nil || media == 0 {
		return ErrNotTsunagu
	}
	return nil
}

// Stage checks src and sets it to replace the database at dbPath on the next start.
func Stage(ctx context.Context, dbPath string, src io.Reader) error {
	pending := PendingPath(dbPath)
	tmp := pending + ".tmp"
	removeDB(tmp)
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, src)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = Inspect(ctx, tmp)
	}
	if err != nil {
		removeDB(tmp)
		return err
	}
	removeDB(pending)
	return os.Rename(tmp, pending)
}

// StageSnapshot stages one of this server's own snapshots, by name.
func StageSnapshot(ctx context.Context, dbPath, dir, name string) error {
	if filepath.Base(name) != name || filepath.Ext(name) != ".db" {
		return fmt.Errorf("invalid snapshot name %q", name)
	}
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer f.Close()
	return Stage(ctx, dbPath, f)
}

// ApplyPending swaps in a staged restore, if there is one, before the server opens dbPath. The database it
// replaces is kept in dir as pre-restore-<time>.db. It reports whether a restore was applied.
func ApplyPending(ctx context.Context, dbPath, dir string) (bool, error) {
	pending := PendingPath(dbPath)
	if _, err := os.Stat(pending); err != nil {
		return false, nil
	}
	fail := func(err error) (bool, error) {
		// Set the snapshot aside so the server still starts on its own database.
		_ = os.Rename(pending, pending+".failed")
		return false, fmt.Errorf("restoring the database: %w", err)
	}
	if err := Inspect(ctx, pending); err != nil {
		return fail(err)
	}

	_, statErr := os.Stat(dbPath)
	current := statErr == nil
	if current {
		// Bring it to this build's schema too, so its rows line up with the restored database's columns.
		cur, err := tdb.Open(dbPath)
		if err != nil {
			return fail(err)
		}
		cur.Close()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fail(err)
		}
		undo := filepath.Join(dir, "pre-restore-"+time.Now().Format("20060102-150405")+".db")
		if err := vacuumInto(ctx, dbPath, undo); err != nil {
			return fail(fmt.Errorf("keeping a copy of the current database: %w", err))
		}
	}

	conn, err := tdb.Open(pending) // brings an older snapshot up to this build's schema
	if err != nil {
		return fail(err)
	}
	err = adopt(ctx, conn, dbPath, current)
	if err == nil {
		_, err = conn.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	if cerr := conn.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fail(err)
	}

	removeDB(dbPath)
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(pending + suffix)
	}
	if err := os.Rename(pending, dbPath); err != nil {
		return false, fmt.Errorf("restoring the database: %w", err)
	}
	return true, nil
}

// adopt rewrites the restored database for this device. With current, the device's own settings, extensions
// and repositories come from the database at dbPath.
func adopt(ctx context.Context, conn *sql.DB, dbPath string, current bool) error {
	c, err := conn.Conn(ctx) // ATTACH and TEMP tables belong to one connection
	if err != nil {
		return err
	}
	defer c.Close()
	if current {
		if _, err := c.ExecContext(ctx, `ATTACH DATABASE ? AS cur`, dbPath); err != nil {
			return err
		}
		defer c.ExecContext(context.Background(), `DETACH DATABASE cur`)
	}

	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		if err == nil {
			if _, e := tx.ExecContext(ctx, q, args...); e != nil {
				err = fmt.Errorf("%w (%s)", e, q)
			}
		}
	}

	// Titles point at extensions by row ID, which differ between devices; remember them by package.
	exec(`CREATE TEMP TABLE restore_media_ext AS
		SELECT m.id AS media_id, e.package_name FROM media m JOIN extensions e ON e.id = m.extension_id`)
	// SELECT * would include generated columns such as extensions.needs_update, which can't be inserted.
	copyTable := func(table string) {
		if err != nil {
			return
		}
		var cols []string
		rows, qerr := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
		if qerr != nil {
			err = qerr
			return
		}
		for rows.Next() {
			var c string
			if serr := rows.Scan(&c); serr != nil {
				err = serr
				break
			}
			cols = append(cols, `"`+c+`"`)
		}
		rows.Close()
		list := strings.Join(cols, ", ")
		exec(`INSERT INTO main."` + table + `" (` + list + `) SELECT ` + list + ` FROM cur."` + table + `"`)
	}
	if current {
		exec(`CREATE TEMP TABLE restore_repos AS SELECT * FROM main.repositories`)
		exec(`CREATE TEMP TABLE restore_exts AS SELECT * FROM main.extensions`)
		exec(`DELETE FROM app_settings`)
		copyTable("app_settings")
		exec(`DELETE FROM extensions`)
		exec(`DELETE FROM repositories`)
		copyTable("repositories")
		copyTable("extensions")
		// A title whose extension this device lacks keeps it, listed but not installed, with the repository it
		// came from. Its sync key stays the same and the app can offer to install it.
		exec(`INSERT INTO repositories (index_url, name, content_type, added_at, last_synced_at)
			SELECT index_url, name, content_type, added_at, last_synced_at FROM restore_repos s
			WHERE NOT EXISTS (SELECT 1 FROM repositories r WHERE r.index_url = s.index_url)
			  AND s.id IN (SELECT repository_id FROM restore_exts
			               WHERE package_name IN (SELECT package_name FROM restore_media_ext))`)
		exec(`INSERT INTO extensions (repository_id, package_name, name, version, content_type, lang, icon_url,
				apk_url, jar_url, installed, enabled, discovered_at, is_nsfw, supports_latest, source_id, base_url)
			SELECT r.id, s.package_name, s.name, s.version, s.content_type, s.lang, s.icon_url,
				s.apk_url, s.jar_url, FALSE, s.enabled, s.discovered_at, s.is_nsfw, s.supports_latest, s.source_id, s.base_url
			FROM restore_exts s
			JOIN restore_repos sr ON sr.id = s.repository_id
			JOIN repositories r ON r.index_url = sr.index_url
			WHERE s.package_name IN (SELECT package_name FROM restore_media_ext)
			  AND NOT EXISTS (SELECT 1 FROM extensions e WHERE e.package_name = s.package_name)`)
		exec(`DROP TABLE restore_repos`)
		exec(`DROP TABLE restore_exts`)
	} else {
		// A device with no database yet: keep the catalog, but nothing is installed here.
		exec(`DELETE FROM app_settings`)
		exec(`UPDATE extensions SET installed = FALSE, installed_at = NULL, jar_path = NULL, icon_local_path = NULL`)
	}
	exec(`UPDATE media SET extension_id = (
			SELECT e.id FROM extensions e JOIN restore_media_ext r ON r.package_name = e.package_name
			WHERE r.media_id = media.id)
		WHERE id IN (SELECT media_id FROM restore_media_ext)`)
	exec(`DROP TABLE restore_media_ext`)

	// Downloaded and cached files stayed on the other device.
	exec(`DELETE FROM downloads`)
	exec(`DELETE FROM scheduled_deletions`)
	exec(`UPDATE media SET cover_local_path = NULL`)
	exec(`UPDATE manga_pages SET local_path = NULL`)
	exec(`UPDATE novel_chapter_content SET local_path = NULL`)
	exec(`UPDATE anime_episode_streams SET local_path = NULL`)

	// Sync last, since the writes above queue sync changes. Clearing it gives this device a fresh identity on
	// the next start, which records the restored library as its own; keeping the other device's would make it
	// impersonate that device. Its name stays, and it pairs again with other devices.
	if err == nil {
		var tables []string
		rows, qerr := tx.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'sync\_%' ESCAPE '\'`)
		if qerr != nil {
			return qerr
		}
		for rows.Next() {
			var t string
			if serr := rows.Scan(&t); serr != nil {
				rows.Close()
				return serr
			}
			tables = append(tables, t)
		}
		rows.Close()
		for _, t := range tables {
			exec(`DELETE FROM "` + t + `"`)
		}
	}
	if current {
		exec(`INSERT INTO sync_meta (key, value) SELECT key, value FROM cur.sync_meta WHERE key = 'name'`)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func vacuumInto(ctx context.Context, src, dest string) error {
	conn, err := tdb.OpenRaw(src)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `VACUUM INTO ?`, dest)
	return err
}

// removeDB removes a SQLite file and the journals next to it.
func removeDB(path string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suffix)
	}
}
