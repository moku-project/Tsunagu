package sync

import (
	"context"
	"time"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sandbox"
)

type LibraryUpdateProgress struct {
	Running      bool
	Total        int
	Done         int
	CurrentTitle string
	NewChapters  int
	FailedTitles []string
	StartedAt    time.Time
	FinishedAt   time.Time
}

func (s *Syncer) LibraryUpdateStatus() LibraryUpdateProgress {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	p := s.updateProg
	p.FailedTitles = append([]string(nil), s.updateProg.FailedTitles...)
	return p
}

func (s *Syncer) LibraryUpdateTargets(ctx context.Context, folderID *int64) ([]int64, error) {
	if folderID == nil {
		return s.q.ListUpdateTargetMediaIDs(ctx)
	}
	rows, err := s.q.ListMediaInFolder(ctx, *folderID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, m := range rows {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// StartLibraryUpdate queues an update of ids for RunLibraryUpdates, unless one is already running.
func (s *Syncer) StartLibraryUpdate(ids []int64) bool {
	s.updateMu.Lock()
	if s.updateProg.Running {
		s.updateMu.Unlock()
		return false
	}

	s.updateProg = LibraryUpdateProgress{
		Running:   true,
		Total:     len(ids),
		StartedAt: time.Now(),
	}
	s.updateMu.Unlock()
	s.updates <- ids
	return true
}

// RunLibraryUpdates runs the updates StartLibraryUpdate queues, one at a time, until ctx ends.
func (s *Syncer) RunLibraryUpdates(ctx context.Context, sc *sandbox.SupervisedClient) {
	for {
		select {
		case <-ctx.Done():
			return
		case ids := <-s.updates:
			s.runLibraryUpdate(ctx, sc, ids)
		}
	}
}

func (s *Syncer) runLibraryUpdate(ctx context.Context, sc *sandbox.SupervisedClient, ids []int64) {
	defer func() {
		s.updateMu.Lock()
		s.updateProg.Running = false
		s.updateProg.CurrentTitle = ""
		s.updateProg.FinishedAt = time.Now()
		s.updateMu.Unlock()
		// An update cut short by shutdown didn't finish.
		if s.onFinished != nil && ctx.Err() == nil {
			s.onFinished(ctx)
		}
	}()

	release := sc.Hold()
	defer release()

	if _, err := sc.Ensure(ctx); err != nil {
		s.updateMu.Lock()
		s.updateProg.FailedTitles = append(s.updateProg.FailedTitles, "sandbox unavailable: "+err.Error())
		s.updateMu.Unlock()
		return
	}

	for _, id := range ids {
		m, err := s.q.GetMedia(ctx, id)
		if err != nil {
			continue
		}

		s.updateMu.Lock()
		s.updateProg.CurrentTitle = m.Title
		s.updateMu.Unlock()

		before, _ := s.q.ListChaptersByMedia(ctx, id)

		var after []sqlcgen.Chapter
		c, err := sc.Ensure(ctx)
		if err == nil {
			after, err = s.SyncChapters(ctx, c, id)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.updateMu.Lock()
			s.updateProg.FailedTitles = append(s.updateProg.FailedTitles, m.Title)
			s.updateProg.Done++
			s.updateMu.Unlock()
			// A failing source waits for its interval too.
			if s.onChecked != nil {
				s.onChecked(ctx, id, nil)
			}
			continue
		}
		newIDs := newChapterIDs(before, after)
		if s.onChecked != nil {
			s.onChecked(ctx, id, newIDs)
		}

		s.updateMu.Lock()
		s.updateProg.NewChapters += len(newIDs)
		s.updateProg.Done++
		s.updateMu.Unlock()
	}
}
