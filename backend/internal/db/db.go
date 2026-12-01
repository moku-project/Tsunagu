package db

import (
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
