package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"
)

// compactEvery is how often the file is rewritten to reclaim free pages.
const compactEvery = 7 * 24 * time.Hour

// CompactIfDue rewrites the database weekly; it holds every write, so call it first.
func CompactIfDue(conn *sql.DB) error {
	var last string
	err := conn.QueryRow(`SELECT value FROM app_settings WHERE key = 'db.compacted_at'`).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if at, err := time.Parse(time.RFC3339, last); err == nil && time.Since(at) < compactEvery {
		return nil
	}
	// Stamped first, so a rewrite that kills the process isn't retried every start.
	if _, err := conn.Exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('db.compacted_at', ?, CURRENT_TIMESTAMP)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	start := time.Now()
	ctx := context.Background()
	c, err := conn.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	// The rewrite builds a whole copy, which must not be held in memory.
	if _, err := c.ExecContext(ctx, `PRAGMA temp_store = FILE`); err != nil {
		return err
	}
	defer c.ExecContext(ctx, `PRAGMA temp_store = MEMORY`)
	if _, err := c.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("compact the database: %w", err)
	}
	if _, err := c.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("checkpoint after compacting: %w", err)
	}
	log.Printf("compacted the database in %s", time.Since(start).Round(time.Millisecond))
	return nil
}
