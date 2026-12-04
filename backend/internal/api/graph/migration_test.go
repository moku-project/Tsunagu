package graph

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tsunagu/backend/internal/api/graph/model"
	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

func migrationResolver(t *testing.T, migrate func(ctx context.Context, id int64, ext, external string) (sqlcgen.Medium, error)) *Resolver {
	t.Helper()
	conn, err := tdb.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	for i, title := range []string{"One", "Two", "Three"} {
		if _, err := conn.Exec(`INSERT INTO media (id, external_id, content_type, title) VALUES (?, ?, 'manga', ?)`, i+1, "/old/"+title, title); err != nil {
			t.Fatal(err)
		}
	}
	r := &Resolver{Q: sqlcgen.New(conn)}
	r.migrationJobs().migrate = migrate
	return r
}

func waitFinished(t *testing.T, r *Resolver) *model.MigrationJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if j := r.migrationJobs().snapshot(); j != nil && !j.Running {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("migration never finished")
	return nil
}

func items(n int) []*model.MigrationItemInput {
	var out []*model.MigrationItemInput
	for i := 1; i <= n; i++ {
		out = append(out, &model.MigrationItemInput{MediaID: string(rune('0' + i)), ToExtensionID: "9", ToExternalID: "/new"})
	}
	return out
}

func TestMigrationJobRunsEveryItem(t *testing.T) {
	r := migrationResolver(t, func(ctx context.Context, id int64, ext, external string) (sqlcgen.Medium, error) {
		switch id {
		case 2:
			return sqlcgen.Medium{}, errors.New("source is down")
		case 3:
			return sqlcgen.Medium{}, context.DeadlineExceeded
		}
		return sqlcgen.Medium{ID: 100 + id, ExtensionID: sql.NullInt64{Int64: 9, Valid: true}}, nil
	})
	if _, err := r.startMigration(items(3)); err != nil {
		t.Fatal(err)
	}
	job := waitFinished(t, r)
	if job.Total != 3 || job.Done != 3 || job.Failed != 2 || job.FinishedAt == nil {
		t.Fatalf("job %+v", job)
	}
	one := job.Items[0]
	if one.State != model.MigrationItemStateMigrated || one.NewMediaID == nil || *one.NewMediaID != "101" || one.Title != "One" ||
		one.FromExternalID == nil || *one.FromExternalID != "/old/One" {
		t.Errorf("migrated item %+v", one)
	}
	if job.Items[1].State != model.MigrationItemStateFailed || *job.Items[1].Error != "source is down" {
		t.Errorf("failed item %+v", job.Items[1])
	}
	if e := job.Items[2].Error; e == nil || !strings.Contains(*e, "took longer") {
		t.Errorf("timeout not explained: %v", e)
	}
}

func TestMigrationJobCancelsAndRefusesASecond(t *testing.T) {
	release := make(chan struct{})
	r := migrationResolver(t, func(ctx context.Context, id int64, ext, external string) (sqlcgen.Medium, error) {
		if id == 1 {
			select { // the title in progress when cancel arrives
			case <-release:
			case <-ctx.Done():
				return sqlcgen.Medium{}, ctx.Err()
			}
		}
		return sqlcgen.Medium{ID: 100 + id}, nil
	})
	if _, err := r.startMigration(items(3)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.startMigration(items(1)); !errors.Is(err, errMigrationRunning) {
		t.Fatalf("second migration while one runs: %v", err)
	}
	r.cancelMigration()
	close(release)
	job := waitFinished(t, r)
	if !job.Cancelled {
		t.Error("not marked cancelled")
	}
	for _, it := range job.Items {
		if it.State != model.MigrationItemStateSkipped {
			t.Errorf("item %s = %s, want SKIPPED after cancel", it.MediaID, it.State)
		}
	}
	// Once it's over, a new one may start.
	if _, err := r.startMigration(items(1)); err != nil {
		t.Fatalf("new migration after cancel: %v", err)
	}
	waitFinished(t, r)
}
