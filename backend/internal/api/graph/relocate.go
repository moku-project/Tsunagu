package graph

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"tsunagu/backend/internal/api/graph/model"
	"tsunagu/backend/internal/download"
)

// downloadsMoveTimeout bounds a whole downloads move; copying a large
// library to a slow disk takes a long time, but not forever.
const downloadsMoveTimeout = 12 * time.Hour

// downloadsMoves runs downloads-folder moves in the background, like
// migrations: one at a time, the last staying readable until the next.
type downloadsMoves struct {
	mu  sync.Mutex
	job *model.DownloadsMoveJob
	res download.RelocateResult
	err error
	// done closes when the current job ends.
	done chan struct{}
	seq  int
}

var errDownloadsMoveRunning = errors.New("the downloads folder is already being moved; wait for it to finish")

func (r *Resolver) downloadsMoveJobs() *downloadsMoves {
	r.downloadsMovesOnce.Do(func() { r.downloadsMovesState = &downloadsMoves{} })
	return r.downloadsMovesState
}

func (m *downloadsMoves) snapshot() *model.DownloadsMoveJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.job == nil {
		return nil
	}
	cp := *m.job
	return &cp
}

func phaseModel(p download.RelocatePhase) model.DownloadsMovePhase {
	switch p {
	case download.PhaseCopying:
		return model.DownloadsMovePhaseCopying
	case download.PhaseUpdating:
		return model.DownloadsMovePhaseUpdating
	case download.PhaseCleaning:
		return model.DownloadsMovePhaseCleaning
	default:
		return model.DownloadsMovePhasePreparing
	}
}

// startDownloadsMove starts a move and returns its job and a channel closed
// when it ends.
func (r *Resolver) startDownloadsMove(newPath string, migrate bool) (*model.DownloadsMoveJob, <-chan struct{}, error) {
	jobs := r.downloadsMoveJobs()
	jobs.mu.Lock()
	if jobs.job != nil && jobs.job.Running {
		jobs.mu.Unlock()
		return nil, nil, errDownloadsMoveRunning
	}
	jobs.seq++
	jobs.job = &model.DownloadsMoveJob{
		ID:        strconv.Itoa(jobs.seq),
		Running:   true,
		NewPath:   newPath,
		Migrate:   migrate,
		Phase:     model.DownloadsMovePhasePreparing,
		StartedAt: time.Now(),
	}
	jobs.res, jobs.err = download.RelocateResult{}, nil
	done := make(chan struct{})
	jobs.done = done
	jobs.mu.Unlock()

	go r.runDownloadsMove(jobs, done, newPath, migrate)
	return jobs.snapshot(), done, nil
}

func (r *Resolver) runDownloadsMove(jobs *downloadsMoves, done chan struct{}, newPath string, migrate bool) {
	ctx, cancel := context.WithTimeout(context.Background(), downloadsMoveTimeout)
	defer cancel()
	res, err := r.Dm.Relocate(ctx, newPath, download.RelocateOptions{
		Migrate: migrate,
		Progress: func(p download.RelocateProgress) {
			jobs.mu.Lock()
			jobs.job.Phase = phaseModel(p.Phase)
			jobs.job.TotalFiles, jobs.job.TotalBytes = int32(p.TotalFiles), float64(p.TotalBytes)
			jobs.job.MovedFiles, jobs.job.MovedBytes = int32(p.MovedFiles), float64(p.MovedBytes)
			jobs.mu.Unlock()
		},
		// Runs while downloading is still paused, so no chapter starts in
		// the old folder after the switch.
		Commit: func(resolved string) error {
			persist := resolved
			if abs, aerr := filepath.Abs(r.MediaDir); aerr == nil && abs == resolved {
				persist = ""
			}
			if _, err := r.Cfg.Set(ctx, "downloads_dir", persist); err != nil {
				return fmt.Errorf("persist downloads_dir: %w", err)
			}
			return nil
		},
	})

	jobs.mu.Lock()
	now := time.Now()
	jobs.job.Running, jobs.job.FinishedAt = false, &now
	jobs.job.NewPath = res.NewPath
	if res.NewPath == "" {
		jobs.job.NewPath = newPath
	}
	jobs.job.MovedFiles, jobs.job.MovedBytes = int32(res.MovedFiles), float64(res.MovedBytes)
	if err != nil {
		msg := err.Error()
		jobs.job.Phase, jobs.job.Error = model.DownloadsMovePhaseFailed, &msg
	} else {
		jobs.job.Phase = model.DownloadsMovePhaseDone
	}
	jobs.res, jobs.err = res, err
	jobs.mu.Unlock()
	close(done)
}

// relocateDownloads keeps the original blocking mutation working for older
// apps: it starts a move and waits for it. If the request ends first the move
// carries on, and its outcome is in downloadsMoveJob.
func (r *Resolver) relocateDownloads(ctx context.Context, newPath string, migrate bool) (*model.RelocateDownloadsResult, error) {
	_, done, err := r.startDownloadsMove(newPath, migrate)
	if err != nil {
		return nil, err
	}
	select {
	case <-done:
	case <-ctx.Done():
		return nil, fmt.Errorf("the downloads move continues on the server; follow downloadsMoveJob: %w", ctx.Err())
	}
	jobs := r.downloadsMoveJobs()
	jobs.mu.Lock()
	res, err := jobs.res, jobs.err
	jobs.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &model.RelocateDownloadsResult{
		NewPath:    res.NewPath,
		Migrated:   migrate,
		MovedFiles: int32(res.MovedFiles),
		MovedBytes: float64(res.MovedBytes),
	}, nil
}
