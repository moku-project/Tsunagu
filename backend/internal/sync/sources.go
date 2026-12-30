package sync

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
	"tsunagu/backend/internal/titles"
)

func listingFromDetails(ext sqlcgen.Extension, d *sandboxv1.EntryDetails) titles.Listing {
	return titles.Listing{
		Extension:   ext,
		ExternalID:  d.SourceEntryId,
		Title:       d.Title,
		CoverURL:    d.CoverUrl,
		Description: d.Description,
		Status:      d.Status,
		Author:      strings.Join(d.GetAuthors(), ", "),
		Artist:      strings.Join(d.GetArtists(), ", "),
		Genres:      nonEmpty(d.GetGenres()),
		WithDetails: true,
	}
}

func isActiveSource(m sqlcgen.Medium, src sqlcgen.MediaSource) bool {
	return m.ExtensionID == src.ExtensionID && m.ExternalID == src.ExternalID
}

func (s *Syncer) AttachSource(ctx context.Context, c *sandbox.Client, mediaID int64, packageName, externalID string, makeActive, force bool) (sqlcgen.Medium, error) {
	if _, err := s.q.GetMedia(ctx, mediaID); err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get media %d: %w", mediaID, err)
	}
	ext, err := s.q.GetExtensionByPackageName(ctx, packageName)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("lookup extension %s: %w", packageName, err)
	}
	details, err := c.GetDetails(ctx, packageName, externalID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get details for %s/%s: %w", packageName, externalID, err)
	}
	listing := listingFromDetails(ext, details)
	if listing.ExternalID == "" {
		listing.ExternalID = externalID
	}
	src, err := s.titles.Attach(ctx, mediaID, listing, force)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	if src, err = s.learnSeasons(ctx, src, details); err != nil {
		return sqlcgen.Medium{}, err
	}
	// The added source's chapters, once, so its chapter count is known and it's ready to switch to.
	if err := s.syncSourceChapters(ctx, c, src); err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("fetch chapters of the added source: %w", err)
	}
	if makeActive {
		if _, err := s.SetActiveSource(ctx, src.ID); err != nil {
			return sqlcgen.Medium{}, err
		}
		// Now the active source, its details become the title's.
		if _, err := s.upsertEntryFromDetails(ctx, c, ext, details); err != nil {
			return sqlcgen.Medium{}, err
		}
	}
	return s.q.GetMedia(ctx, mediaID)
}

func (s *Syncer) SetActiveSource(ctx context.Context, sourceID int64) (sqlcgen.Medium, error) {
	src, err := s.q.GetMediaSource(ctx, sourceID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("source %d: %w", sourceID, titles.ErrNotFound)
	}
	previous, err := s.activeSource(ctx, src.MediaID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	if _, err := s.titles.SetActive(ctx, sourceID); err != nil {
		return sqlcgen.Medium{}, err
	}
	if previous != 0 && previous != sourceID {
		if err := s.carryReadState(ctx, src.MediaID, previous, sourceID); err != nil {
			return sqlcgen.Medium{}, err
		}
	}
	s.rerank(ctx, src.MediaID)
	return s.q.GetMedia(ctx, src.MediaID)
}

func (s *Syncer) ReorderSources(ctx context.Context, mediaID int64, order []int64) (sqlcgen.Medium, error) {
	previous, err := s.activeSource(ctx, mediaID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	if err := s.titles.Reorder(ctx, mediaID, order); err != nil {
		return sqlcgen.Medium{}, err
	}
	if len(order) > 0 && previous != 0 && previous != order[0] {
		if err := s.carryReadState(ctx, mediaID, previous, order[0]); err != nil {
			return sqlcgen.Medium{}, err
		}
	}
	s.rerank(ctx, mediaID)
	return s.q.GetMedia(ctx, mediaID)
}

func (s *Syncer) RemoveSource(ctx context.Context, sourceID int64, deleteDownloads titles.DeleteDownloads) (sqlcgen.Medium, error) {
	mediaID, err := s.titles.Remove(ctx, sourceID, deleteDownloads)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	s.rerank(ctx, mediaID)
	return s.q.GetMedia(ctx, mediaID)
}

// SplitSource moves a source out into a title of its own.
func (s *Syncer) SplitSource(ctx context.Context, sourceID int64) (sqlcgen.Medium, error) {
	src, err := s.q.GetMediaSource(ctx, sourceID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	split, err := s.titles.Split(ctx, sourceID)
	if err != nil {
		return split, err
	}
	s.rerank(ctx, src.MediaID, split.ID)
	return s.q.GetMedia(ctx, split.ID)
}

// MergeTitles folds one title into another; titles matched to different works only with force.
func (s *Syncer) MergeTitles(ctx context.Context, intoID, fromID int64, force bool) (sqlcgen.Medium, error) {
	if err := s.titles.Merge(ctx, intoID, fromID, force); err != nil {
		return sqlcgen.Medium{}, err
	}
	s.rerank(ctx, intoID)
	return s.q.GetMedia(ctx, intoID)
}

// Titles exposes the title store to callers that create titles outside a sync.
func (s *Syncer) Titles() *titles.Store { return s.titles }

// activeSource returns the id of a title's active source, or 0 when it has none.
func (s *Syncer) activeSource(ctx context.Context, mediaID int64) (int64, error) {
	sources, err := s.q.ListMediaSources(ctx, mediaID)
	if err != nil || len(sources) == 0 {
		return 0, err
	}
	return sources[0].ID, nil
}

func (s *Syncer) carryReadState(ctx context.Context, mediaID, fromSource, toSource int64) error {
	from, err := s.q.ListChaptersBySource(ctx, fromSource)
	if err != nil {
		return err
	}
	to, err := s.q.ListChaptersBySource(ctx, toSource)
	if err != nil || len(to) == 0 {
		return err
	}
	progress, err := s.q.ListReadingProgressBySource(ctx, fromSource)
	if err != nil {
		return err
	}
	existing, err := s.q.ListReadingProgressBySource(ctx, toSource)
	if err != nil {
		return err
	}
	have := make(map[int64]bool, len(existing))
	for _, p := range existing {
		have[p.ChapterID] = true
	}
	byChapter := make(map[int64]sqlcgen.ReadingProgress, len(progress))
	for _, p := range progress {
		byChapter[p.ChapterID] = p
	}
	match := chapterMatcher(to)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := s.q.WithTx(tx)
	for _, old := range from {
		ch, ok := match(old)
		if !ok {
			continue
		}
		if p, read := byChapter[old.ID]; read && !have[ch.ID] {
			if _, err := qtx.UpsertReadingProgress(ctx, sqlcgen.UpsertReadingProgressParams{
				MediaID: mediaID, ChapterID: ch.ID, Progress: p.Progress, Completed: p.Completed,
				PositionSeconds: p.PositionSeconds, DurationSeconds: p.DurationSeconds,
			}); err != nil {
				return fmt.Errorf("carry progress to chapter %d: %w", ch.ID, err)
			}
			have[ch.ID] = true
		}
		if old.Bookmarked && !ch.Bookmarked {
			if _, err := qtx.SetChapterBookmarked(ctx, sqlcgen.SetChapterBookmarkedParams{Bookmarked: true, ID: ch.ID, MediaID: mediaID}); err != nil {
				return fmt.Errorf("carry bookmark to chapter %d: %w", ch.ID, err)
			}
		}
	}
	return tx.Commit()
}

// A season's own details often describe its series, so whether a source has seasons is learned once.
func (s *Syncer) learnSeasons(ctx context.Context, src sqlcgen.MediaSource, details *sandboxv1.EntryDetails) (sqlcgen.MediaSource, error) {
	if src.HasSeasons.Valid {
		return src, nil
	}
	return s.setHasSeasons(ctx, src, details.HasSeasons)
}

func (s *Syncer) setHasSeasons(ctx context.Context, src sqlcgen.MediaSource, hasSeasons bool) (sqlcgen.MediaSource, error) {
	if src.HasSeasons.Valid && src.HasSeasons.Bool == hasSeasons {
		return src, nil
	}
	src, err := s.q.SetMediaSourceHasSeasons(ctx, sqlcgen.SetMediaSourceHasSeasonsParams{
		HasSeasons: sql.NullBool{Bool: hasSeasons, Valid: true},
		ID:         src.ID,
	})
	if err != nil {
		return src, fmt.Errorf("record seasons of source %d: %w", src.ID, err)
	}
	return src, nil
}

// RecordSeasons stores the seasons the content filter allows and returns them beside what each was stored as.
func (s *Syncer) RecordSeasons(ctx context.Context, ext sqlcgen.Extension, all []*sandboxv1.EntryDetails) ([]*sandboxv1.EntryDetails, []titles.Found, error) {
	var seasons []*sandboxv1.EntryDetails
	listings := make([]titles.Listing, 0, len(all))
	for _, d := range all {
		if s.allowed(d.Title, d.GetGenres()) {
			seasons = append(seasons, d)
			listings = append(listings, listingFromDetails(ext, d))
		}
	}
	found, err := s.titles.ForSources(ctx, listings)
	if err != nil {
		return nil, nil, fmt.Errorf("record seasons: %w", err)
	}
	for i, f := range found {
		if found[i].Source, err = s.setHasSeasons(ctx, f.Source, seasons[i].HasSeasons); err != nil {
			return nil, nil, err
		}
		if !isActiveSource(f.Title, f.Source) {
			continue
		}
		s.detailsChanged(ctx, f.Title.ID)
	}
	return seasons, found, nil
}
