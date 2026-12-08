package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

//go:embed migrations/0001_init.sql
var migration0001 string

//go:embed migrations/0002_lazy_hydration.sql
var migration0002 string

//go:embed migrations/0003_updates_and_cover_override.sql
var migration0003 string

//go:embed migrations/0004_tracker_records.sql
var migration0004 string

//go:embed migrations/0005_metadata_links.sql
var migration0005 string

//go:embed migrations/0006_chapter_scanlator.sql
var migration0006 string

//go:embed migrations/0007_metadata_cover.sql
var migration0007 string

//go:embed migrations/0008_app_settings.sql
var migration0008 string

//go:embed migrations/0009_content_filter.sql
var migration0009 string

//go:embed migrations/0010_folder_library_invariant.sql
var migration0010 string

//go:embed migrations/0011_normalize_extension_lang.sql
var migration0011 string

//go:embed migrations/0012_extension_source_id.sql
var migration0012 string

//go:embed migrations/0013_round_chapter_numbers.sql
var migration0013 string

//go:embed migrations/0014_moderate_filter_mature_exempt.sql
var migration0014 string

//go:embed migrations/0015_metadata_search_cooldown.sql
var migration0015 string

//go:embed migrations/0016_chapter_latest_index.sql
var migration0016 string

//go:embed migrations/0017_reading_progress_and_chapter_order_index.sql
var migration0017 string

//go:embed migrations/0018_repair_anime_episode_identifiers.sql
var migration0018 string

//go:embed migrations/0019_folder_content_types.sql
var migration0019 string

//go:embed migrations/0020_automation.sql
var migration0020 string

//go:embed migrations/0021_chapter_bookmarks.sql
var migration0021 string

//go:embed migrations/0022_extension_base_url.sql
var migration0022 string

//go:embed migrations/0023_moku_sync.sql
var migration0023 string

//go:embed migrations/0024_sync_seen.sql
var migration0024 string

//go:embed migrations/0025_reading_history.sql
var migration0025 string

//go:embed migrations/0026_title_sources.sql
var migration0026 string

//go:embed migrations/0027_title_names.sql
var migration0027 string

//go:embed migrations/0028_scanlator_names.sql
var migration0028 string

// rebuildsTables lists migrations that rebuild a table other tables reference. They run with foreign
// keys off, so dropping the old table doesn't cascade into the rows that point at it, and with legacy
// rename so renaming the new table into place doesn't trip over views it dropped and recreates.
var rebuildsTables = map[string]bool{
	"0026_title_sources.sql": true,
}

var migrations = []struct {
	name string
	sql  string
}{
	{"0001_init.sql", migration0001},
	{"0002_lazy_hydration.sql", migration0002},
	{"0003_updates_and_cover_override.sql", migration0003},
	{"0004_tracker_records.sql", migration0004},
	{"0005_metadata_links.sql", migration0005},
	{"0006_chapter_scanlator.sql", migration0006},
	{"0007_metadata_cover.sql", migration0007},
	{"0008_app_settings.sql", migration0008},
	{"0009_content_filter.sql", migration0009},
	{"0010_folder_library_invariant.sql", migration0010},
	{"0011_normalize_extension_lang.sql", migration0011},
	{"0012_extension_source_id.sql", migration0012},
	{"0013_round_chapter_numbers.sql", migration0013},
	{"0014_moderate_filter_mature_exempt.sql", migration0014},
	{"0015_metadata_search_cooldown.sql", migration0015},
	{"0016_chapter_latest_index.sql", migration0016},
	{"0017_reading_progress_and_chapter_order_index.sql", migration0017},
	{"0018_repair_anime_episode_identifiers.sql", migration0018},
	{"0019_folder_content_types.sql", migration0019},
	{"0020_automation.sql", migration0020},
	{"0021_chapter_bookmarks.sql", migration0021},
	{"0022_extension_base_url.sql", migration0022},
	{"0023_moku_sync.sql", migration0023},
	{"0024_sync_seen.sql", migration0024},
	{"0025_reading_history.sql", migration0025},
	{"0026_title_sources.sql", migration0026},
	{"0027_title_names.sql", migration0027},
	{"0028_scanlator_names.sql", migration0028},
}

func Open(path string) (*sql.DB, error) {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	conn, err := sql.Open(driverName, path+dsnPragmas)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	conn.SetMaxOpenConns(16)
	conn.SetConnMaxIdleTime(5 * time.Minute)

	if err := migrate(conn); err != nil {
		conn.Close()
		return nil, err
	}

	return conn, nil
}

func migrate(conn *sql.DB) error {
	if _, err := conn.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			name TEXT PRIMARY KEY,
			applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied := map[string]bool{}
	rows, err := conn.Query(`SELECT name FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return fmt.Errorf("scan schema_migrations: %w", err)
		}
		applied[name] = true
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close schema_migrations rows: %w", err)
	}

	ordered := append([]struct {
		name string
		sql  string
	}{}, migrations...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].name < ordered[j].name })

	for _, m := range ordered {
		if applied[m.name] {
			continue
		}
		if rebuildsTables[m.name] {
			if err := migrateRebuild(conn, m.name, m.sql); err != nil {
				return err
			}
			continue
		}
		tx, err := conn.Begin()
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", m.name, err)
		}
		if _, err := tx.Exec(m.sql); err != nil {
			tx.Rollback()
			return fmt.Errorf("apply migration %s: %w", m.name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations (name) VALUES (?)`, m.name); err != nil {
			tx.Rollback()
			return fmt.Errorf("record migration %s: %w", m.name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", m.name, err)
		}
	}

	return nil
}

// migrateRebuild applies a migration that rebuilds a referenced table, following SQLite's procedure for
// schema changes ALTER TABLE can't make: foreign keys off on one connection (it can't change inside a
// transaction), the rebuild in a transaction, and a foreign key check before committing.
func migrateRebuild(conn *sql.DB, name, script string) (err error) {
	ctx := context.Background()
	c, err := conn.Conn(ctx)
	if err != nil {
		return fmt.Errorf("connection for migration %s: %w", name, err)
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("disable foreign keys for %s: %w", name, err)
	}
	defer func() {
		if _, e := c.ExecContext(ctx, `PRAGMA foreign_keys = ON`); e != nil && err == nil {
			err = fmt.Errorf("re-enable foreign keys after %s: %w", name, e)
		}
		if _, e := c.ExecContext(ctx, `PRAGMA legacy_alter_table = OFF`); e != nil && err == nil {
			err = fmt.Errorf("restore rename mode after %s: %w", name, e)
		}
	}()
	if _, err := c.ExecContext(ctx, `PRAGMA legacy_alter_table = ON`); err != nil {
		return fmt.Errorf("legacy rename for %s: %w", name, err)
	}

	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", name, err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, script); err != nil {
		return fmt.Errorf("apply migration %s: %w", name, err)
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("foreign key check for %s: %w", name, err)
	}
	broken := 0
	for rows.Next() {
		broken++
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("foreign key check for %s: %w", name, err)
	}
	if broken > 0 {
		return fmt.Errorf("migration %s would leave %d rows pointing at missing rows", name, broken)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (name) VALUES (?)`, name); err != nil {
		return fmt.Errorf("record migration %s: %w", name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %s: %w", name, err)
	}
	return nil
}

// OpenRaw opens a database without migrating it, for inspecting one this server didn't create.
func OpenRaw(path string) (*sql.DB, error) {
	return sql.Open(driverName, path)
}

// KnownMigration reports whether this build has the named migration.
func KnownMigration(name string) bool {
	for _, m := range migrations {
		if m.name == name {
			return true
		}
	}
	return false
}
