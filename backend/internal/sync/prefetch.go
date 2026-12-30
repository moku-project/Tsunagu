package sync

import (
	"context"
	"fmt"
	"log"
	"time"

	"tsunagu/backend/internal/sandbox"
	"tsunagu/backend/internal/sleep"
	"tsunagu/backend/internal/titles"
)

const (
	// prefetchPages of a new source's popular list are stored, so browsing by genre finds its titles before anyone opens it.
	prefetchPages = 4
	prefetchGap   = 2 * time.Second
	// prefetchStartDelay lets the extensions reload before sources left empty by an earlier run are asked.
	prefetchStartDelay = 2 * time.Minute
)

// WakePrefetch looks for sources with no stored titles now, for after an extension is installed and loaded.
func (s *Syncer) WakePrefetch() {
	select {
	case s.prefetchWake <- struct{}{}:
	default:
	}
}

// SetBrowseFilter keeps titles the content filter hides out of what a prefetch stores, as browsing does.
func (s *Syncer) SetBrowseFilter(allowed func(title string, genres []string) bool) {
	s.browseAllowed = allowed
}

// RunPrefetch stores the first pages of each installed source no title has come from yet, trying each once a run.
func (s *Syncer) RunPrefetch(ctx context.Context, sc *sandbox.SupervisedClient) {
	tried := map[int64]bool{}
	start := time.After(prefetchStartDelay)
	for {
		select {
		case <-ctx.Done():
			return
		case <-start:
		case <-s.prefetchWake:
		}
		ids, err := s.q.ListExtensionsWithoutTitles(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("prefetch: %v", err)
			}
			continue
		}
		for _, id := range ids {
			if tried[id] {
				continue
			}
			tried[id] = true
			if err := s.prefetch(ctx, sc, id); err != nil && ctx.Err() == nil {
				log.Printf("prefetch: %v", err)
			}
		}
	}
}

func (s *Syncer) prefetch(ctx context.Context, sc *sandbox.SupervisedClient, id int64) error {
	ext, err := s.q.GetExtension(ctx, id)
	if err != nil {
		return err
	}
	release := sc.Hold()
	defer release()
	c, err := sc.Ensure(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", ext.Name, err)
	}
	stored := 0
	for page := int32(1); page <= prefetchPages; page++ {
		if page > 1 && !sleep.For(ctx, prefetchGap) {
			return nil
		}
		resp, err := c.GetPopularManga(ctx, ext.PackageName, page)
		if err != nil {
			return fmt.Errorf("%s page %d: %w", ext.Name, page, err)
		}
		listings := make([]titles.Listing, 0, len(resp.Results))
		for _, r := range resp.Results {
			if s.browseAllowed == nil || s.browseAllowed(r.Title, r.GetGenres()) {
				listings = append(listings, titles.Listing{Extension: ext, ExternalID: r.SourceEntryId, Title: r.Title, CoverURL: r.CoverUrl, Genres: r.GetGenres()})
			}
		}
		if _, err := s.RecordListings(ctx, listings); err != nil {
			return fmt.Errorf("%s page %d: %w", ext.Name, page, err)
		}
		stored += len(listings)
		if !resp.HasNextPage {
			break
		}
	}
	log.Printf("prefetch: stored %d titles from %s", stored, ext.Name)
	return nil
}
