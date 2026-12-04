package backup

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Info struct {
	Name      string
	Path      string
	Bytes     int64
	CreatedAt time.Time
	Kind      string
}

func CreateSnapshot(ctx context.Context, db *sql.DB, dir string) (Info, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Info{}, err
	}
	name := snapshotPrefix + time.Now().Format(snapshotLayout) + ".db"
	dest := filepath.Join(dir, name)
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return Info{}, fmt.Errorf("vacuum into %s: %w", dest, err)
	}
	info, err := os.Stat(dest)
	if err != nil {
		return Info{}, err
	}
	return Info{Name: name, Path: dest, Bytes: info.Size(), CreatedAt: info.ModTime(), Kind: "sqlite"}, nil
}

func List(dir string) ([]Info, error) {
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		var kind string
		switch {
		case strings.HasSuffix(e.Name(), ".db"):
			kind = "sqlite"
		case strings.HasSuffix(e.Name(), ".tachibk"):
			kind = "mihon"
		default:
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Info{Name: e.Name(), Path: filepath.Join(dir, e.Name()), Bytes: info.Size(), CreatedAt: info.ModTime(), Kind: kind})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func Delete(dir, name string) error {
	clean := filepath.Base(name)
	if clean != name || clean == "." || clean == ".." {
		return fmt.Errorf("invalid backup name %q", name)
	}
	return os.Remove(filepath.Join(dir, clean))
}

const (
	snapshotPrefix = "tsunagu-"
	snapshotLayout = "20060102-150405"
)

// isSnapshot reports whether name is one of the server's own snapshots
// (tsunagu-<time>.db). Other .db files in the folder, such as the
// pre-restore-*.db kept to undo a restore, are not.
func isSnapshot(name string) bool {
	return strings.HasPrefix(name, snapshotPrefix) && strings.HasSuffix(name, ".db")
}

// snapshotTime is when a snapshot was taken, from its name, falling back to
// the file's modification time.
func snapshotTime(i Info) time.Time {
	stamp := strings.TrimSuffix(strings.TrimPrefix(i.Name, snapshotPrefix), ".db")
	if t, err := time.ParseInLocation(snapshotLayout, stamp, time.Local); err == nil {
		return t
	}
	return i.CreatedAt
}

// SnapshotDue reports whether the newest snapshot in dir is older than
// interval, or there is none. Scheduling by the newest snapshot rather than by
// a timer started at boot means a server that never runs for a whole interval
// at a time (a desktop app, a phone) still gets its backups.
func SnapshotDue(dir string, interval time.Duration, now time.Time) (bool, error) {
	all, err := List(dir)
	if err != nil {
		return false, err
	}
	var newest time.Time
	for _, i := range all {
		if !isSnapshot(i.Name) {
			continue
		}
		if t := snapshotTime(i); t.After(newest) {
			newest = t
		}
	}
	return newest.IsZero() || now.Sub(newest) >= interval, nil
}

// PruneSnapshots keeps the newest keep snapshots and deletes older ones. It
// only ever deletes tsunagu-*.db; a restore's undo copy (pre-restore-*.db)
// and anything else in the folder are left alone.
func PruneSnapshots(dir string, keep int) error {
	if keep <= 0 {
		return nil
	}
	all, err := List(dir)
	if err != nil {
		return err
	}
	var snaps []Info
	for _, i := range all {
		if i.Kind == "sqlite" && isSnapshot(i.Name) {
			snaps = append(snaps, i)
		}
	}
	if len(snaps) <= keep {
		return nil
	}
	sort.Slice(snaps, func(a, b int) bool { return snapshotTime(snaps[a]).After(snapshotTime(snaps[b])) })
	for _, i := range snaps[keep:] {
		if err := os.Remove(i.Path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// RunScheduled takes a snapshot whenever the newest one is older than
// interval, checking at once and then every check, until ctx ends.
func RunScheduled(ctx context.Context, db *sql.DB, dir string, interval, check time.Duration, keep int) {
	t := time.NewTicker(check)
	defer t.Stop()
	for {
		due, err := SnapshotDue(dir, interval, time.Now())
		if err != nil {
			log.Printf("scheduled backup: %v", err)
		} else if due {
			if _, err := CreateSnapshot(ctx, db, dir); err != nil {
				if ctx.Err() == nil {
					log.Printf("scheduled backup: %v", err)
				}
			} else if err := PruneSnapshots(dir, keep); err != nil {
				log.Printf("scheduled backup: prune: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
