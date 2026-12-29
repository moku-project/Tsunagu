package metadata

import (
	"context"
	"log"
	"maps"
	"slices"
	"sync"
	"time"
)

// Stored queues titles just stored for RunLocalMatching.
func (m *Manager) Stored(ids []int64) {
	m.pendingMu.Lock()
	for _, id := range ids {
		m.pending[id] = true
	}
	m.pendingMu.Unlock()
	select {
	case m.stored <- struct{}{}:
	default:
	}
}

// RunLocalMatching matches queued titles against the kept databases, one batch at a time, until ctx ends.
func (m *Manager) RunLocalMatching(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stored:
		}
		m.pendingMu.Lock()
		ids := slices.Collect(maps.Keys(m.pending))
		clear(m.pending)
		m.pendingMu.Unlock()
		m.MatchLocally(ctx, ids)
	}
}

const (
	lookupQueue   = 256
	lookupWorkers = 2
	lookupTimeout = 30 * time.Second
)

// Enrich queues a title for AutoEnrich if it's in the library; nothing is queued while the queue is full.
func (m *Manager) Enrich(mediaID int64) {
	select {
	case m.lookups <- mediaID:
	default:
		log.Printf("metadata: lookup queue full; skipping media %d", mediaID)
	}
}

// RunLookups works through titles queued by Enrich until ctx ends.
func (m *Manager) RunLookups(ctx context.Context) {
	var wg sync.WaitGroup
	for range lookupWorkers {
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case id := <-m.lookups:
					jctx, cancel := context.WithTimeout(ctx, lookupTimeout)
					if media, err := m.q.GetMedia(jctx, id); err == nil && media.AddedAt.Valid {
						m.AutoEnrich(jctx, id)
					}
					cancel()
				}
			}
		})
	}
	wg.Wait()
}

// MatchLocally matches titles against every kept database, so even titles only browsed get their genres and tags at once.
func (m *Manager) MatchLocally(ctx context.Context, ids []int64) {
	for _, src := range m.sources {
		if l := m.locals[src.Key]; l != nil && m.Enabled(ctx, src) {
			for _, id := range l.MatchTitles(ctx, ids) {
				m.rerank(id)
			}
		}
	}
}
