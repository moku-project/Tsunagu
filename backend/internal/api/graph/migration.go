package graph

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"tsunagu/backend/internal/api/graph/model"
	"tsunagu/backend/internal/db/sqlcgen"
)

// migrateOne moves a library title to another source: the new title takes over its progress, folders and
// tracker links. Shared by migrateMedia and the bulk migration job.
func (r *Resolver) migrateOne(ctx context.Context, fromID int64, toExtensionID, toExternalID string) (sqlcgen.Medium, error) {
	ext, err := r.resolveExtension(ctx, toExtensionID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	c, err := r.Sc.Ensure(ctx)
	if err != nil {
		return sqlcgen.Medium{}, err
	}

	oldLinks, _ := r.Tk.LinksByMedia(ctx, fromID)

	m, err := r.Sy.MigrateMedia(ctx, c, fromID, ext.PackageName, toExternalID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}

	for _, l := range oldLinks {
		key := r.Tk.KeyForAccountID(ctx, l.TrackerAccountID)
		if key == "" {
			continue
		}
		_, _ = r.Tk.Bind(ctx, key, m.ID, l.ExternalTrackerID)
	}

	if r.Md != nil {
		go r.Md.AutoEnrich(context.Background(), m.ID)
	}
	go r.Tk.SyncMediaProgress(context.Background(), m.ID)
	return m, nil
}

// migrationTimeout bounds one title: fetching its new source's details and chapters can hang on a slow site.
const migrationTimeout = 3 * time.Minute

// migrations runs bulk source migrations on the server, so a whole batch finishes even if the app that
// started it closes, crashes or reloads; apps follow it through migrationJob. One runs at a time, and the
// last one stays readable until the next starts.
type migrations struct {
	mu      sync.Mutex
	job     *model.MigrationJob
	cancel  context.CancelFunc
	seq     int
	migrate func(ctx context.Context, fromID int64, toExtensionID, toExternalID string) (sqlcgen.Medium, error)
}

var errMigrationRunning = errors.New("a migration is already running; wait for it or cancel it first")

func (r *Resolver) migrationJobs() *migrations {
	r.migrationsOnce.Do(func() { r.migrationsState = &migrations{migrate: r.migrateOne} })
	return r.migrationsState
}

func (m *migrations) snapshot() *model.MigrationJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.job == nil {
		return nil
	}
	cp := *m.job
	cp.Items = make([]*model.MigrationItem, len(m.job.Items))
	for i, it := range m.job.Items {
		c := *it
		cp.Items[i] = &c
	}
	return &cp
}

func (r *Resolver) startMigration(items []*model.MigrationItemInput) (*model.MigrationJob, error) {
	if len(items) == 0 {
		return nil, errors.New("nothing to migrate")
	}
	jobs := r.migrationJobs()
	jobs.mu.Lock()
	if jobs.job != nil && jobs.job.Running {
		jobs.mu.Unlock()
		return nil, errMigrationRunning
	}
	jobs.seq++
	job := &model.MigrationJob{
		ID:        strconv.Itoa(jobs.seq),
		Running:   true,
		Total:     int32(len(items)),
		StartedAt: time.Now(),
	}
	ids := make([]int64, len(items))
	for i, in := range items {
		id, err := parseID(in.MediaID)
		if err != nil {
			jobs.mu.Unlock()
			return nil, err
		}
		ids[i] = id
		job.Items = append(job.Items, &model.MigrationItem{
			MediaID:       in.MediaID,
			State:         model.MigrationItemStatePending,
			ToExtensionID: in.ToExtensionID,
			ToExternalID:  in.ToExternalID,
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	jobs.job, jobs.cancel = job, cancel
	jobs.mu.Unlock()

	go r.runMigration(ctx, jobs, ids)
	return jobs.snapshot(), nil
}

func (r *Resolver) runMigration(ctx context.Context, jobs *migrations, ids []int64) {
	defer func() {
		jobs.mu.Lock()
		now := time.Now()
		jobs.job.Running = false
		jobs.job.FinishedAt = &now
		for _, it := range jobs.job.Items {
			if it.State == model.MigrationItemStatePending {
				it.State = model.MigrationItemStateSkipped
			}
		}
		jobs.cancel()
		jobs.mu.Unlock()
	}()

	for i, id := range ids {
		if ctx.Err() != nil {
			return
		}
		jobs.mu.Lock()
		item := jobs.job.Items[i]
		item.State = model.MigrationItemStateMigrating
		to, toExt := item.ToExternalID, item.ToExtensionID
		jobs.mu.Unlock()

		// The old title's source, for apps that key per-title settings by it.
		var fromExt, fromExternal, title string
		if old, err := r.Q.GetMedia(ctx, id); err == nil {
			title, fromExternal = old.Title, old.ExternalID
			if old.ExtensionID.Valid {
				fromExt = strconv.FormatInt(old.ExtensionID.Int64, 10)
			}
		}

		itemCtx, cancel := context.WithTimeout(ctx, migrationTimeout)
		m, err := jobs.migrate(itemCtx, id, toExt, to)
		cancel()

		jobs.mu.Lock()
		item.Title = title
		if fromExt != "" {
			item.FromExtensionID = &fromExt
		}
		if fromExternal != "" {
			item.FromExternalID = &fromExternal
		}
		switch {
		case err == nil:
			newID := strconv.FormatInt(m.ID, 10)
			item.State, item.NewMediaID = model.MigrationItemStateMigrated, &newID
			if m.ExtensionID.Valid {
				ext := strconv.FormatInt(m.ExtensionID.Int64, 10)
				item.ToExtensionID = ext
			}
		case ctx.Err() != nil:
			item.State = model.MigrationItemStateSkipped // cancelled mid-title; the title stays where it was
		default:
			msg := err.Error()
			if errors.Is(err, context.DeadlineExceeded) {
				msg = "the new source took longer than " + migrationTimeout.String() + " to answer"
			}
			item.State, item.Error = model.MigrationItemStateFailed, &msg
			jobs.job.Failed++
		}
		jobs.job.Done++
		jobs.mu.Unlock()
	}
}

func (r *Resolver) cancelMigration() *model.MigrationJob {
	jobs := r.migrationJobs()
	jobs.mu.Lock()
	if jobs.cancel != nil && jobs.job != nil && jobs.job.Running {
		jobs.job.Cancelled = true
		jobs.cancel()
	}
	jobs.mu.Unlock()
	return jobs.snapshot()
}
