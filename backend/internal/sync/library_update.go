package sync

import (
	"context"
	"sync"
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

// StartLibraryUpdate queues an update of ids unless one is running.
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

	s.updateSources(ctx, sc.Ensure, ids)
}

const (
	updateSourcesAtOnce = 4
	// A source that fails this many titles in a row is taken as down for the rest of the update.
	sourceDownAfter = 3
)

// updateSources checks each source's titles in order, several sources at once.
func (s *Syncer) updateSources(ctx context.Context, ensure func(context.Context) (*sandbox.Client, error), ids []int64) {
	var order []int64
	bySource := map[int64][]int64{}
	for _, id := range ids {
		var key int64
		if srcs, err := s.q.ListMediaSources(ctx, id); err == nil && len(srcs) > 0 {
			key = srcs[0].ExtensionID.Int64
		}
		if _, ok := bySource[key]; !ok {
			order = append(order, key)
		}
		bySource[key] = append(bySource[key], id)
	}

	slots := make(chan struct{}, updateSourcesAtOnce)
	var wg sync.WaitGroup
	for _, key := range order {
		slots <- struct{}{}
		wg.Add(1)
		go func(ids []int64) {
			defer wg.Done()
			defer func() { <-slots }()
			s.updateSource(ctx, ensure, ids)
		}(bySource[key])
	}
	wg.Wait()
}

func (s *Syncer) updateSource(ctx context.Context, ensure func(context.Context) (*sandbox.Client, error), ids []int64) {
	failures := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		m, err := s.q.GetMedia(ctx, id)
		if err != nil {
			continue
		}
		if failures >= sourceDownAfter {
			s.failUpdate(ctx, id, m.Title)
			continue
		}

		s.updateMu.Lock()
		s.updateProg.CurrentTitle = m.Title
		s.updateMu.Unlock()

		before, _ := s.q.ListChaptersByMedia(ctx, id)
		var after []sqlcgen.Chapter
		c, err := ensure(ctx)
		if err == nil {
			after, err = s.SyncChapters(ctx, c, id)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			s.failUpdate(ctx, id, m.Title)
			continue
		}
		failures = 0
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

func (s *Syncer) failUpdate(ctx context.Context, id int64, title string) {
	s.updateMu.Lock()
	s.updateProg.FailedTitles = append(s.updateProg.FailedTitles, title)
	s.updateProg.Done++
	s.updateMu.Unlock()
	// A failing source waits for its interval too.
	if s.onChecked != nil {
		s.onChecked(ctx, id, nil)
	}
}
