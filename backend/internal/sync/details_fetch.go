package sync

import (
	"context"
	"fmt"
	"log"
	gosync "sync"
	"sync/atomic"
	"time"

	"tsunagu/backend/internal/sandbox"
	"tsunagu/backend/internal/sleep"
)

const (
	// A source's details are fetched one at a time, this far apart, so no source sees a burst.
	detailsGap = 2 * time.Second
	// Sources fetched from at once.
	detailsSources = 3
	detailsBatch   = 300
	// After this many failures in a row a source is left until the next idle round.
	detailsMaxFailures = 3
	detailsIdle        = 15 * time.Minute
)

// RunDetailsFetch fetches details for titles a source listed but nobody opened, until ctx ends.
func (s *Syncer) RunDetailsFetch(ctx context.Context, sc *sandbox.SupervisedClient, enabled func() bool) {
	for {
		more := false
		if enabled() {
			more = s.fetchDetailsRound(ctx, sc)
		}
		if more {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.detailsWake:
		case <-time.After(detailsIdle):
		}
	}
}

// WakeDetailsFetch starts a round now, for titles a search just listed.
func (s *Syncer) WakeDetailsFetch() {
	select {
	case s.detailsWake <- struct{}{}:
	default:
	}
}

// fetchDetailsRound works through one batch, newest titles first; it reports whether more are waiting.
func (s *Syncer) fetchDetailsRound(ctx context.Context, sc *sandbox.SupervisedClient) bool {
	rows, err := s.q.ListMediaNeedingDetails(ctx, detailsBatch)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("details fetch: %v", err)
		}
		return false
	}
	if len(rows) == 0 {
		return false
	}
	var order []int64
	queues := map[int64][]int64{}
	for _, r := range rows {
		ext := r.ExtensionID.Int64
		if _, ok := queues[ext]; !ok {
			order = append(order, ext)
		}
		queues[ext] = append(queues[ext], r.ID)
	}
	jobs := make(chan []int64)
	var wg gosync.WaitGroup
	var gaveUp atomic.Bool
	for range min(detailsSources, len(order)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ids := range jobs {
				if !s.fetchSourceDetails(ctx, sc, ids) {
					gaveUp.Store(true)
				}
			}
		}()
	}
	for _, ext := range order {
		select {
		case jobs <- queues[ext]:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	// A source that keeps failing waits for the idle gap rather than being retried straight away.
	return ctx.Err() == nil && !gaveUp.Load() && len(rows) == detailsBatch
}

// fetchSourceDetails fetches one source's titles in turn, backing off as failures add up; false if it gave up.
func (s *Syncer) fetchSourceDetails(ctx context.Context, sc *sandbox.SupervisedClient, ids []int64) bool {
	failures := 0
	for i, id := range ids {
		if i > 0 && !sleep.For(ctx, detailsGap<<failures) {
			return true
		}
		if err := s.q.SetDetailsAttempted(ctx, id); err != nil {
			if ctx.Err() != nil {
				return true
			}
			log.Printf("details fetch: %v", err)
			return false
		}
		// Shared with an open of the same title, so the source is asked once.
		_, err, _ := s.fetches.Do(fmt.Sprintf("hydrate:%d", id), func() (any, error) {
			return nil, s.fetchListedDetails(ctx, sc, id)
		})
		if err == nil {
			failures = 0
			continue
		}
		// Shutdown cut the fetch short; the source didn't fail.
		if ctx.Err() != nil {
			return true
		}
		failures++
		log.Printf("details fetch: title %d: %v", id, err)
		if failures == detailsMaxFailures {
			return false
		}
	}
	return true
}

// fetchListedDetails skips the cover download, since nobody has looked at the title yet.
func (s *Syncer) fetchListedDetails(ctx context.Context, sc *sandbox.SupervisedClient, id int64) error {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil || m.DetailsFetchedAt.Valid || !m.ExtensionID.Valid {
		return err
	}
	ext, err := s.q.GetExtension(ctx, m.ExtensionID.Int64)
	if err != nil {
		return fmt.Errorf("get extension %d: %w", m.ExtensionID.Int64, err)
	}
	c, err := sc.Ensure(ctx)
	if err != nil {
		return fmt.Errorf("sandbox unavailable: %w", err)
	}
	details, err := c.GetDetails(ctx, ext.PackageName, m.ExternalID)
	if err != nil {
		return fmt.Errorf("get details for %s/%s: %w", ext.PackageName, m.ExternalID, err)
	}
	if details.SourceEntryId == "" {
		details.SourceEntryId = m.ExternalID
	}
	entry, _, err := s.recordDetails(ctx, ext, details)
	if err != nil {
		return err
	}
	s.rerank(ctx, entry.ID)
	return nil
}
