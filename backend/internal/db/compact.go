package db

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"
)

// compactEvery is how often the file is rewritten to drop the space that updates leave inside its pages.
const compactEvery = 7 * 24 * time.Hour

// CompactIfDue rewrites the database once a week. Rewriting holds every write, so call it before anything else uses the database.
func CompactIfDue(conn *sql.DB) error {
	var last string
	err := conn.QueryRow(`SELECT value FROM app_settings WHERE key = 'db.compacted_at'`).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if at, err := time.Parse(time.RFC3339, last); err == nil && time.Since(at) < compactEvery {
		return nil
	}
	start := time.Now()
	if _, err := conn.Exec(`VACUUM`); err != nil {
		return fmt.Errorf("compact the database: %w", err)
	}
	// The rewrite passes through the write-ahead log, which would otherwise keep its size.
	if _, err := conn.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("checkpoint after compacting: %w", err)
	}
	if _, err := conn.Exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('db.compacted_at', ?, CURRENT_TIMESTAMP)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	log.Printf("compacted the database in %s", time.Since(start).Round(time.Millisecond))
	return nil
}
