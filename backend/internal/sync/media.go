package sync

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"path/filepath"
	"strconv"
	"time"

	"tsunagu/backend/internal/anilistrl"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/image"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
	"tsunagu/backend/internal/titles"
)

func (s *Syncer) SetReadingStatus(ctx context.Context, libraryEntryID int64, systemKey string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reading status tx: %w", err)
	}
	defer tx.Rollback()

	qtx := s.q.WithTx(tx)

	folder, err := qtx.GetFolderBySystemKey(ctx, sql.NullString{String: systemKey, Valid: true})
	if err != nil {
		return fmt.Errorf("get folder %q: %w", systemKey, err)
	}
	if folder.Kind != "reading_status" {
		return fmt.Errorf("folder %q is not a reading-status folder (kind=%s)", systemKey, folder.Kind)
	}

	if err := qtx.RemoveMediaFromFoldersByKind(ctx, sqlcgen.RemoveMediaFromFoldersByKindParams{
		MediaID: libraryEntryID,
		Kind:    "reading_status",
	}); err != nil {
		return fmt.Errorf("remove existing reading status: %w", err)
	}

	if err := qtx.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{
		MediaID:  libraryEntryID,
		FolderID: folder.ID,
	}); err != nil {
		return fmt.Errorf("add to folder %q: %w", systemKey, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reading status tx: %w", err)
	}
	return nil
}

func (s *Syncer) ResolveMedia(ctx context.Context, c *sandbox.Client, packageName, sourceEntryID string, syncChapters bool) (sqlcgen.Medium, error) {
	ext, err := s.q.GetExtensionByPackageName(ctx, packageName)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("lookup extension %s: %w", packageName, err)
	}

	// The entry may be any of a title's sources, not just its active one: opening it opens the title.
	existing, err := s.q.GetMediaBySource(ctx, sqlcgen.GetMediaBySourceParams{
		PackageName: packageName,
		ExternalID:  sourceEntryID,
	})
	if err == nil && existing.DetailsFetchedAt.Valid {

		if syncChapters {
			if _, err := s.SyncChapters(ctx, c, existing.ID); err != nil {
				return sqlcgen.Medium{}, fmt.Errorf("sync chapters for media %d: %w", existing.ID, err)
			}
		}
		_ = s.q.TouchMediaViewed(ctx, existing.ID)
		return s.q.GetMedia(ctx, existing.ID)
	}

	details, err := c.GetDetails(ctx, packageName, sourceEntryID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get details for %s/%s: %w", packageName, sourceEntryID, err)
	}

	entry, err := s.upsertEntryFromDetails(ctx, c, ext, details)
	if err != nil {
		return sqlcgen.Medium{}, err
	}

	if syncChapters {
		if _, err := s.SyncChapters(ctx, c, entry.ID); err != nil {
			return sqlcgen.Medium{}, fmt.Errorf("sync chapters for media %d: %w", entry.ID, err)
		}
	}
	_ = s.q.TouchMediaViewed(ctx, entry.ID)

	return s.q.GetMedia(ctx, entry.ID)
}

func (s *Syncer) SetInLibrary(ctx context.Context, c *sandbox.Client, mediaID int64, inLibrary bool) (sqlcgen.Medium, error) {
	m, err := s.q.GetMedia(ctx, mediaID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get media %d: %w", mediaID, err)
	}

	if inLibrary && !m.DetailsFetchedAt.Valid && m.ExtensionID.Valid {
		ext, err := s.q.GetExtension(ctx, m.ExtensionID.Int64)
		if err != nil {
			return sqlcgen.Medium{}, fmt.Errorf("get extension %d: %w", m.ExtensionID.Int64, err)
		}
		if _, err := s.ResolveMedia(ctx, c, ext.PackageName, m.ExternalID, true); err != nil {
			return sqlcgen.Medium{}, err
		}
	}

	if inLibrary {
		added, err := s.q.AddMediaToLibrary(ctx, mediaID)
		if err == nil {
			anilistrl.Go(enrichTimeout, func(ctx context.Context) { s.maybeEnrich(ctx, mediaID) })
		}
		return added, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	if err := q.RemoveMediaFromAllFolders(ctx, mediaID); err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("clear folders for media %d: %w", mediaID, err)
	}
	removed, err := q.RemoveMediaFromLibrary(ctx, mediaID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return removed, tx.Commit()
}

func (s *Syncer) AddMediaToFolder(ctx context.Context, c *sandbox.Client, mediaID, folderID int64) error {
	if _, err := s.SetInLibrary(ctx, c, mediaID, true); err != nil {
		return fmt.Errorf("add media %d to library for foldering: %w", mediaID, err)
	}
	return s.q.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{MediaID: mediaID, FolderID: folderID})
}

func (s *Syncer) RefreshMetadata(ctx context.Context, c *sandbox.Client, libraryEntryID int64, syncChapters bool) (sqlcgen.Medium, error) {
	if _, err := s.q.GetMedia(ctx, libraryEntryID); err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get media %d: %w", libraryEntryID, err)
	}
	sources, err := s.q.ListMediaSources(ctx, libraryEntryID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("list sources of media %d: %w", libraryEntryID, err)
	}

	// Details come from the active source.
	if len(sources) == 0 || sources[0].Kind != "extension" || !sources[0].ExtensionID.Valid {
		return sqlcgen.Medium{}, fmt.Errorf("library entry %d has no extension (extension was removed)", libraryEntryID)
	}
	active := sources[0]
	ext, err := s.q.GetExtension(ctx, active.ExtensionID.Int64)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get extension %d: %w", active.ExtensionID.Int64, err)
	}
	details, err := c.GetDetails(ctx, ext.PackageName, active.ExternalID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get details for %s/%s: %w", ext.PackageName, active.ExternalID, err)
	}
	if _, err := s.upsertEntryFromDetails(ctx, c, ext, details); err != nil {
		return sqlcgen.Medium{}, err
	}
	medium, err := s.q.GetMedia(ctx, libraryEntryID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}

	if syncChapters {
		if _, err := s.SyncChapters(ctx, c, libraryEntryID); err != nil {
			return sqlcgen.Medium{}, fmt.Errorf("sync chapters for %d: %w", libraryEntryID, err)
		}
	}

	return medium, nil
}

// recordDetails stores what a source's details call says about its entry.
func (s *Syncer) recordDetails(ctx context.Context, ext sqlcgen.Extension, details *sandboxv1.EntryDetails) (sqlcgen.Medium, sqlcgen.MediaSource, error) {
	entry, src, err := s.titles.ForSource(ctx, listingFromDetails(ext, details))
	if err != nil {
		return entry, src, fmt.Errorf("upsert media details: %w", err)
	}
	src, err = s.learnSeasons(ctx, src, details)
	return entry, src, err
}

func (s *Syncer) upsertEntryFromDetails(ctx context.Context, c *sandbox.Client, ext sqlcgen.Extension, details *sandboxv1.EntryDetails) (sqlcgen.Medium, error) {
	entry, src, err := s.recordDetails(ctx, ext, details)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	// A fallback source's details describe it, not the title.
	if !isActiveSource(entry, src) {
		return entry, nil
	}

	coverURL := details.CoverUrl
	if coverURL == "" && entry.CoverPath.Valid {
		coverURL = entry.CoverPath.String
	}
	if coverURL != "" && !entry.CoverLocalPath.Valid {
		img, err := c.GetImageBytes(ctx, ext.PackageName, coverURL)
		if err != nil {
			log.Printf("sync: caching cover for entry %d failed: %v", entry.ID, err)
		} else {
			coverPath, err := image.SaveBytesToFile(img.GetData(), img.GetContentType(), filepath.Join(s.mediaDir, "covers"), strconv.FormatInt(entry.ID, 10))
			if err != nil {
				log.Printf("sync: saving cover for entry %d failed: %v", entry.ID, err)
			} else if err := s.q.UpdateMediaCoverLocalPath(ctx, sqlcgen.UpdateMediaCoverLocalPathParams{
				CoverLocalPath: sql.NullString{String: coverPath, Valid: true},
				ID:             entry.ID,
			}); err != nil {
				log.Printf("sync: recording cover path for entry %d failed: %v", entry.ID, err)
			}
		}
	}

	s.detailsChanged(ctx, entry.ID)
	if refreshed, err := s.q.GetMedia(ctx, entry.ID); err == nil {
		entry = refreshed
	}
	return entry, nil
}

func (s *Syncer) detailsChanged(ctx context.Context, id int64) {
	// Backgrounded: metadata lookups can take the full timeout, and this runs inside mutation resolvers.
	anilistrl.Go(enrichTimeout, func(ctx context.Context) { s.maybeEnrich(ctx, id) })
	s.rerank(ctx, id)
}

// rerank ranks titles for the content filter again after what decides it changed.
// RecordListings stores a page a source listed, in one transaction.
func (s *Syncer) RecordListings(ctx context.Context, listings []titles.Listing) ([]titles.Found, error) {
	found, err := s.titles.ForSources(ctx, listings)
	if err != nil {
		return nil, err
	}
	// Most sources list no genres, so their details are fetched in the background.
	s.WakeDetailsFetch()
	for _, f := range found {
		// Stored titles are listed by genre, so they need the rank their genres give them.
		if f.GenresAdded {
			s.rerank(ctx, f.Title.ID)
		}
	}
	return found, nil
}

func (s *Syncer) rerank(ctx context.Context, ids ...int64) {
	if s.recompute == nil {
		return
	}
	for _, id := range ids {
		if err := s.recompute.RecomputeMedia(ctx, id); err != nil {
			log.Printf("sync: content filter rank for media %d: %v", id, err)
		}
	}
}

const enrichTimeout = 30 * time.Second

func (s *Syncer) maybeEnrich(ctx context.Context, mediaID int64) {
	if s.enricher == nil {
		return
	}
	if m, err := s.q.GetMedia(ctx, mediaID); err != nil || !m.AddedAt.Valid {
		return
	}
	if err := s.enricher.AutoEnrich(ctx, mediaID); err != nil {
		log.Printf("sync: metadata auto-enrich for media %d: %v", mediaID, err)
	}
}

// hydrateWait caps the wait for a never-hydrated entry; past it the DB copy is served and the fetch keeps running.
const hydrateWait = 400 * time.Millisecond

func (s *Syncer) EnsureHydrated(ctx context.Context, sc *sandbox.SupervisedClient, id int64) (sqlcgen.Medium, error) {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	if m.DetailsFetchedAt.Valid || !m.ExtensionID.Valid {
		return m, nil
	}

	s.runShared(fmt.Sprintf("hydrate:%d", id), func() { s.hydrateNow(context.Background(), sc, id) })

	if fresh, err := s.q.GetMedia(ctx, id); err == nil {
		return fresh, nil
	}
	return m, nil
}

func (s *Syncer) hydrateNow(ctx context.Context, sc *sandbox.SupervisedClient, id int64) {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil || m.DetailsFetchedAt.Valid {
		return
	}
	ext, err := s.q.GetExtension(ctx, m.ExtensionID.Int64)
	if err != nil {
		log.Printf("hydrate media %d: get extension %d: %v", id, m.ExtensionID.Int64, err)
		return
	}
	c, err := sc.Ensure(ctx)
	if err != nil {
		log.Printf("hydrate media %d: sandbox unavailable: %v", id, err)
		return
	}
	details, err := c.GetDetails(ctx, ext.PackageName, m.ExternalID)
	if err != nil {
		log.Printf("hydrate media %d: get details for %s/%s: %v", id, ext.PackageName, m.ExternalID, err)
		return
	}
	if _, err := s.upsertEntryFromDetails(ctx, c, ext, details); err != nil {
		log.Printf("hydrate media %d: %v", id, err)
	}
}
