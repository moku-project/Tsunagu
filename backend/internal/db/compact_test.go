package db

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCompactingDropsTheSpaceDeletesLeaveAndWaitsAWeek(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	conn, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TABLE filler (data BLOB); WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000)
		INSERT INTO filler SELECT randomblob(4000) FROM n; DELETE FROM filler; PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	if err := CompactIfDue(conn); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if after.Size() >= before.Size()/2 {
		t.Errorf("file went from %d to %d bytes, want most of it gone", before.Size(), after.Size())
	}
	recent := time.Now().Add(-3 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := conn.Exec(`UPDATE app_settings SET value = ? WHERE key = 'db.compacted_at'`, recent); err != nil {
		t.Fatal(err)
	}
	if err := CompactIfDue(conn); err != nil {
		t.Fatal(err)
	}
	var at string
	conn.QueryRow(`SELECT value FROM app_settings WHERE key = 'db.compacted_at'`).Scan(&at)
	if at != recent {
		t.Errorf("compacted again three days after the last time (recorded %q, want %q)", at, recent)
	}
}
