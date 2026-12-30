package metadata

import (
	"context"
	"log"
	"maps"
	"slices"
	"sync"
	"time"
)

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

// Enrich queues a library title for AutoEnrich; nothing queues while full.
func (m *Manager) Enrich(mediaID int64) {
	select {
	case m.lookups <- mediaID:
	default:
		log.Printf("metadata: lookup queue full; skipping media %d", mediaID)
	}
}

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

// MatchLocally matches against every kept database, so even browsed titles get tags at once.
func (m *Manager) MatchLocally(ctx context.Context, ids []int64) {
	for _, src := range m.sources {
		if l := m.locals[src.Key]; l != nil && m.Enabled(ctx, src) {
			for _, id := range l.MatchTitles(ctx, ids) {
				m.rerank(id)
			}
		}
	}
}
