package sync

import (
	"context"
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
		WithDetails: true,
	}
}

// isActiveSource reports whether src is the source a title's details come from. The title mirrors its
// active source, so comparing the two is enough.
func isActiveSource(m sqlcgen.Medium, src sqlcgen.MediaSource) bool {
	return m.ExtensionID == src.ExtensionID && m.ExternalID == src.ExternalID
}

// MigrateMedia switches a title to another source. The title stays the same title: the new source
// becomes the active one and the old one stays attached, so folders, trackers, history and downloads
// stay where they are and the switch can be undone. Read state carries over to the new source's
// matching chapters, as a migration always did.
func (s *Syncer) MigrateMedia(ctx context.Context, c *sandbox.Client, fromMediaID int64, toPackageName, toExternalID string) (sqlcgen.Medium, error) {
	return s.AttachSource(ctx, c, fromMediaID, toPackageName, toExternalID, true, false)
}

// AttachSource adds a source's entry to a title, merging in the title the entry already belongs to,
// if any, and fetches the entry's chapters. With makeActive the entry becomes the active source: the
// title takes its details and chapter list, and read state carries over to its matching chapters.
// Merging in a title matched to a different work is refused unless force is set.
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

// SetActiveSource makes one of a title's sources the active one: the title's chapter list becomes that
// source's, and read state on the previous active source carries over to its matching chapters.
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
	return s.q.GetMedia(ctx, src.MediaID)
}

// ReorderSources sets the order of a title's sources; the first is the active one, and read state
// carries over to it as in SetActiveSource when that changes.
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
	return s.q.GetMedia(ctx, mediaID)
}

// RemoveSource detaches a source and its chapters from a title; deleteDownloads removes the files of
// any of its chapters that were downloaded.
func (s *Syncer) RemoveSource(ctx context.Context, sourceID int64, deleteDownloads titles.DeleteDownloads) (sqlcgen.Medium, error) {
	mediaID, err := s.titles.Remove(ctx, sourceID, deleteDownloads)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return s.q.GetMedia(ctx, mediaID)
}

// SplitSource moves a source out into a title of its own.
func (s *Syncer) SplitSource(ctx context.Context, sourceID int64) (sqlcgen.Medium, error) {
	return s.titles.Split(ctx, sourceID)
}

// MergeTitles folds one title into another; titles matched to different works only with force.
func (s *Syncer) MergeTitles(ctx context.Context, intoID, fromID int64, force bool) (sqlcgen.Medium, error) {
	if err := s.titles.Merge(ctx, intoID, fromID, force); err != nil {
		return sqlcgen.Medium{}, err
	}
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

// carryReadState copies what was read and bookmarked on one source's chapters onto the matching
// chapters of another source of the title, once, when the title switches to it. Chapters the new source
// already has progress on keep theirs. Matching is the migration's: number, and scanlator where both
// sources list several versions of a chapter.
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
