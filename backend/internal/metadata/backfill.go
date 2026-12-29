package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sleep"
	"tsunagu/backend/internal/titles"
)

const (
	backfillBatch = 50
	// browsedPace spaces lookups of browsed titles, leaving most of a source's rate limit for everything else.
	browsedPace = 10 * time.Second
	idleWait    = time.Hour
	errorWait   = 10 * time.Minute
)

// Backfill looks up titles sources haven't matched yet, until ctx ends: the library first, then browsed titles slowly.
func (m *Manager) Backfill(ctx context.Context) {
	if n, err := m.q.BackfillMissingCoversFromMetadata(ctx); err != nil {
		log.Printf("cover backfill: %v", err)
	} else if n > 0 {
		log.Printf("cover backfill: filled %d media covers from metadata links", n)
	}
	var wg sync.WaitGroup
	for _, src := range m.sources {
		if src.Backfill && src.Lookup != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				m.backfill(ctx, src)
			}()
		}
	}
	wg.Wait()
}

func (m *Manager) backfill(ctx context.Context, src Source) {
	params := sqlcgen.ListMediaToBackfillParams{Covers: jsonList(src.Covers), Browsed: jsonList(src.Browsed), Provider: src.Key, Lim: backfillBatch}
	tidied := false
	matched := 0
	for {
		rows, err := m.q.ListMediaToBackfill(ctx, params)
		if err != nil {
			log.Printf("metadata backfill: %s: %v", src.Key, err)
			return
		}
		if len(rows) == 0 {
			if matched > 0 {
				log.Printf("metadata backfill: %s matched %d titles", src.Key, matched)
				matched = 0
			}
			if !tidied {
				m.recordMissingNames(ctx, src)
				m.refetchUntagged(ctx, src)
				tidied = true
			}
			if !sleep.For(ctx, idleWait) {
				return
			}
			continue
		}
		for _, r := range rows {
			if r.InLibrary == 0 && !sleep.For(ctx, browsedPace) {
				return
			}
			media, err := m.q.GetMedia(ctx, r.ID)
			if err != nil {
				continue
			}
			ok, err := m.tryMatch(ctx, media, src)
			if err != nil {
				// A title that fails on its own is set aside, or the same one would come first again after the wait.
				if ctx.Err() == nil && !errors.Is(err, ErrRateLimited) {
					m.miss(ctx, media.ID, src)
				}
				if !sleep.For(ctx, errorWait) {
					return
				}
				break
			}
			if ok {
				matched++
			}
		}
	}
}

func jsonList(kinds []ContentType) string {
	b, _ := json.Marshal(kinds)
	return string(b)
}

func (m *Manager) recordMissingNames(ctx context.Context, src Source) {
	links, err := m.q.ListMetadataLinksWithoutNames(ctx, src.Key)
	if err != nil || len(links) == 0 {
		return
	}
	log.Printf("metadata backfill: fetching %s names for %d matched titles", src.Key, len(links))
	for _, l := range links {
		if ctx.Err() != nil {
			return
		}
		cand, err := src.Lookup.Fetch(ctx, l.ProviderID)
		if err != nil {
			log.Printf("metadata backfill: names for media %d: %v", l.MediaID, err)
			if errors.Is(err, ErrRateLimited) {
				return
			}
			continue
		}
		if err := titles.SetMetadataNames(ctx, m.q, l.MediaID, src.Key, cand.Names); err != nil {
			log.Printf("metadata backfill: record names for media %d: %v", l.MediaID, err)
		}
	}
}

// refetchUntagged fetches matches made before tags were kept again.
func (m *Manager) refetchUntagged(ctx context.Context, src Source) {
	ids, err := m.q.ListMediaIDsWithoutProviderTags(ctx, src.Key)
	if err != nil || len(ids) == 0 {
		return
	}
	log.Printf("metadata backfill: fetching %s tags for %d titles matched without them", src.Key, len(ids))
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if _, err := m.refetch(ctx, id, src); err != nil {
			log.Printf("metadata backfill: refresh tags for media %d: %v", id, err)
			if errors.Is(err, ErrRateLimited) {
				return
			}
		}
	}
}
