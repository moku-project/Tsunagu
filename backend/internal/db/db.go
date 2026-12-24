package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

type migration struct{ name, sql string }

// migrations apply in file-name order, the order fs.ReadDir returns them in.
var migrations = loadMigrations()

func loadMigrations() []migration {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		panic(err)
	}
	out := make([]migration, len(entries))
	for i, e := range entries {
		b, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			panic(err)
		}
		out[i] = migration{e.Name(), string(b)}
	}
	return out
}

// rebuildsTables run with foreign keys off so dropping the old table doesn't cascade.
var rebuildsTables = map[string]bool{
	"0026_title_sources.sql": true,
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
	// SQLite picks bad indexes without statistics; optimize only analyzes tables that need it.
	if _, err := conn.Exec(`PRAGMA optimize=0x10002`); err != nil {
		conn.Close()
		return nil, fmt.Errorf("optimize: %w", err)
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

	for _, m := range migrations {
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

// migrateRebuild toggles foreign keys outside the transaction; SQLite ignores it inside one.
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
