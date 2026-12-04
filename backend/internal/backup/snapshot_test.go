package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tsunagu/backend/internal/db"
)

func touch(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func snapName(at time.Time) string { return snapshotPrefix + at.Format(snapshotLayout) + ".db" }

// The restore's undo copy is a .db in the same folder; pruning used to count
// it as an old snapshot and delete it.
func TestPruneSnapshotsKeepsRestoreUndo(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i := 0; i < 4; i++ {
		touch(t, dir, snapName(now.Add(-time.Duration(i)*24*time.Hour)))
	}
	touch(t, dir, "pre-restore-20200101-000000.db")
	touch(t, dir, "import-20200101-000000.tachibk")

	if err := PruneSnapshots(dir, 2); err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{snapName(now), snapName(now.Add(-24 * time.Hour)), "pre-restore-20200101-000000.db", "import-20200101-000000.tachibk"} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Errorf("%s deleted: %v", keep, err)
		}
	}
	for _, gone := range []string{snapName(now.Add(-48 * time.Hour)), snapName(now.Add(-72 * time.Hour))} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s kept", gone)
		}
	}
}

func TestSnapshotDue(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if due, err := SnapshotDue(dir, 24*time.Hour, now); err != nil || !due {
		t.Fatalf("empty folder: due=%v err=%v, want due", due, err)
	}
	touch(t, dir, "pre-restore-"+now.Format(snapshotLayout)+".db") // not a snapshot
	touch(t, dir, snapName(now.Add(-25*time.Hour)))
	if due, _ := SnapshotDue(dir, 24*time.Hour, now); !due {
		t.Fatal("a 25h old snapshot with a 24h interval should be due")
	}
	touch(t, dir, snapName(now.Add(-2*time.Hour)))
	if due, _ := SnapshotDue(dir, 24*time.Hour, now); due {
		t.Fatal("a 2h old snapshot with a 24h interval should not be due")
	}
}

// A desktop or phone server rarely runs 24 hours straight, so a timer
// started at boot never fired. The schedule now snapshots at startup when one
// is due.
func TestRunScheduledSnapshotsAtStartup(t *testing.T) {
	tmp := t.TempDir()
	conn, err := db.Open(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	dir := filepath.Join(tmp, "backups")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { RunScheduled(ctx, conn, dir, 24*time.Hour, time.Hour, 3); close(done) }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if due, _ := SnapshotDue(dir, 24*time.Hour, time.Now()); !due {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no snapshot taken at startup")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-done
}
