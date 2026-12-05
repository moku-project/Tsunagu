package backup

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"

	"tsunagu/backend/internal/backup/mihonpb"
	"tsunagu/backend/internal/chapternum"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/titles"
)

// Mihon's reserved source ID for local manga (LocalSource.ID = 0L).
const localSourceID = 0

type ImportResult struct {
	MangaImported      int
	MangaSkipped       int
	CategoriesImported int
	TrackingImported   int
	Warnings           []string
}

func derefOr(s *string, fallback string) string {
	if s == nil {
		return fallback
	}
	return *s
}

func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// Import adds a Mihon backup to the library through q, row by row. ImportDB
// is the faster and safer choice when a database handle is available.
func Import(ctx context.Context, q *sqlcgen.Queries, b *mihonpb.Backup) (ImportResult, error) {
	return importWith(ctx, b, func(fn func(*sqlcgen.Queries) error) error { return fn(q) })
}

// importBatch is how many titles ImportDB commits at a time.
const importBatch = 25

// ImportDB adds a Mihon backup to the library in transactions of
// importBatch titles. A title is never left half imported (some chapters
// but not its progress), it is much faster than a commit per row, and other
// writers get a turn between batches. On an error, batches already
// committed stay.
func ImportDB(ctx context.Context, db *sql.DB, b *mihonpb.Backup) (ImportResult, error) {
	q := sqlcgen.New(db)
	return importWith(ctx, b, func(fn func(*sqlcgen.Queries) error) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := fn(q.WithTx(tx)); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	})
}

// importWith runs the import, handing each unit of work (the categories,
// then each batch of titles) to inTx.
func importWith(ctx context.Context, b *mihonpb.Backup, inTx func(func(*sqlcgen.Queries) error) error) (ImportResult, error) {
	var res ImportResult
	var (
		extBySourceID map[int64]sqlcgen.Extension
		accountByType map[string]sqlcgen.TrackerAccount
		catFolderID   map[int64]int64
	)
	err := inTx(func(q *sqlcgen.Queries) error {
		var err error
		extBySourceID, accountByType, catFolderID, err = importSetup(ctx, q, b, &res)
		return err
	})
	if err != nil {
		return res, err
	}
	for start := 0; start < len(b.Manga); start += importBatch {
		end := min(start+importBatch, len(b.Manga))
		batch := ImportResult{}
		err := inTx(func(q *sqlcgen.Queries) error {
			batch = ImportResult{}
			for _, bm := range b.Manga[start:end] {
				if err := importManga(ctx, q, bm, extBySourceID, accountByType, catFolderID, &batch); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return res, err
		}
		res.MangaImported += batch.MangaImported
		res.MangaSkipped += batch.MangaSkipped
		res.TrackingImported += batch.TrackingImported
		res.Warnings = append(res.Warnings, batch.Warnings...)
	}
	return res, nil
}

func importSetup(ctx context.Context, q *sqlcgen.Queries, b *mihonpb.Backup, res *ImportResult) (map[int64]sqlcgen.Extension, map[string]sqlcgen.TrackerAccount, map[int64]int64, error) {

	extensions, err := q.ListInstalledExtensionsWithSourceID(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	extBySourceID := make(map[int64]sqlcgen.Extension, len(extensions))
	for _, e := range extensions {
		extBySourceID[e.SourceID] = e
	}

	accounts, err := q.ListTrackerAccounts(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	accountByType := make(map[string]sqlcgen.TrackerAccount, len(accounts))
	for _, a := range accounts {
		accountByType[a.TrackerType] = a
	}

	catFolderID := make(map[int64]int64, len(b.Categories))
	for i, c := range b.Categories {
		existing, err := q.GetCustomFolderByName(ctx, c.Name)
		if err == nil {
			catFolderID[int64(i)] = existing.ID
			continue
		}
		if err != sql.ErrNoRows {
			return nil, nil, nil, err
		}
		created, err := q.CreateFolder(ctx, sqlcgen.CreateFolderParams{Name: c.Name})
		if err != nil {
			return nil, nil, nil, err
		}
		catFolderID[int64(i)] = created.ID
		res.CategoriesImported++
	}

	return extBySourceID, accountByType, catFolderID, nil
}

func importManga(ctx context.Context, q *sqlcgen.Queries, bm *mihonpb.BackupManga, extBySourceID map[int64]sqlcgen.Extension, accountByType map[string]sqlcgen.TrackerAccount, catFolderID map[int64]int64, res *ImportResult) error {
	var media sqlcgen.Medium
	var source sqlcgen.MediaSource

	if bm.Source == localSourceID {
		ct, ok := localsource.ParseLocalExternalID(bm.Url)
		if !ok {
			res.MangaSkipped++
			res.Warnings = append(res.Warnings, fmt.Sprintf("skipped %q: local-source entry with an unrecognized URL", bm.Title))
			return nil
		}
		m, err := upsertLocalMedia(ctx, q, ct, bm)
		if err != nil {
			return err
		}
		if source, err = titles.EnsureLocalSource(ctx, q, m); err != nil {
			return err
		}
		media = m
	} else {
		ext, ok := extBySourceID[bm.Source]
		if !ok {
			res.MangaSkipped++
			res.Warnings = append(res.Warnings, fmt.Sprintf("skipped %q: matching source not installed", bm.Title))
			return nil
		}

		// An entry that is already a source of a title (even a fallback one) lands on that title.
		m, src, err := titles.ForSource(ctx, q, titles.Listing{
			Extension:   ext,
			ExternalID:  bm.Url,
			Title:       bm.Title,
			CoverURL:    derefOr(bm.ThumbnailUrl, ""),
			Description: derefOr(bm.Description, ""),
			Status:      mangaStatusFromInt[bm.Status],
			Author:      derefOr(bm.Author, ""),
			Artist:      derefOr(bm.Artist, ""),
			WithDetails: true,
		})
		if err != nil {
			return err
		}
		media, source = m, src
	}
	if _, err := q.AddMediaToLibrary(ctx, media.ID); err != nil {
		return err
	}

	for _, catIdx := range bm.Categories {
		folderID, ok := catFolderID[catIdx]
		if !ok {
			continue
		}
		if err := q.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{MediaID: media.ID, FolderID: folderID}); err != nil {
			return err
		}
	}

	for _, bc := range bm.Chapters {
		ch, err := q.CreateChapter(ctx, sqlcgen.CreateChapterParams{
			MediaID:     media.ID,
			SourceID:    source.ID,
			ExternalID:  bc.Url,
			Title:       nullString(bc.Name),
			Number:      sql.NullFloat64{Float64: chapternum.Round(float64(bc.ChapterNumber)), Valid: true},
			UploadedAt:  sql.NullInt64{Int64: bc.DateUpload / 1000, Valid: bc.DateUpload > 0},
			SourceOrder: sql.NullInt64{Int64: bc.SourceOrder, Valid: true},
			Scanlator:   derefOr(bc.Scanlator, ""),
		})
		if err != nil {
			return err
		}
		if bc.Bookmark {
			if _, err := q.SetChapterBookmarked(ctx, sqlcgen.SetChapterBookmarkedParams{
				Bookmarked: true, ID: ch.ID, MediaID: media.ID,
			}); err != nil {
				return err
			}
		}
		if bc.Read {
			if _, err := q.UpsertReadingProgress(ctx, sqlcgen.UpsertReadingProgressParams{
				MediaID:   media.ID,
				ChapterID: ch.ID,
				Progress:  1,
				Completed: true,
			}); err != nil {
				return err
			}
		}
	}

	for _, bt := range bm.Tracking {
		trackerType, ok := trackerSyncIDToKey[bt.SyncId]
		if !ok {
			continue
		}
		acct, ok := accountByType[trackerType]
		if !ok {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%q: not logged into %s, tracking skipped", bm.Title, trackerType))
			continue
		}
		remoteID := ""
		switch {
		case bt.MediaId != 0:
			remoteID = strconv.FormatInt(bt.MediaId, 10)
		case bt.MediaIdInt != 0:
			remoteID = strconv.FormatInt(int64(bt.MediaIdInt), 10)
		}
		if remoteID == "" {
			continue
		}
		if _, err := q.UpsertTrackerLink(ctx, sqlcgen.UpsertTrackerLinkParams{
			MediaID:           media.ID,
			TrackerAccountID:  acct.ID,
			ExternalTrackerID: remoteID,
			LibraryID:         nullString(strconv.FormatInt(bt.LibraryId, 10)),
			TrackerTitle:      bt.Title,
			RemoteUrl:         bt.TrackingUrl,
			Status:            int64(bt.Status),
			LastChapterRead:   float64(bt.LastChapterRead),
			TotalChapters:     int64(bt.TotalChapters),
			Score:             float64(bt.Score),
			Private:           b2i(bt.Private),
			SyncProgress:      true,
		}); err != nil {
			return err
		}
		res.TrackingImported++
	}

	res.MangaImported++
	return nil
}

// Looks up by external_id — NULL extension_id never conflicts in SQLite, so
// UpsertMediaDetails's ON CONFLICT can't dedupe local rows.
func upsertLocalMedia(ctx context.Context, q *sqlcgen.Queries, contentType string, bm *mihonpb.BackupManga) (sqlcgen.Medium, error) {
	existing, err := q.GetLocalMediaByExternalID(ctx, bm.Url)
	if err == nil {
		return existing, nil
	}
	if err != sql.ErrNoRows {
		return sqlcgen.Medium{}, err
	}
	return q.CreateLocalMedia(ctx, sqlcgen.CreateLocalMediaParams{
		ExternalID:  bm.Url,
		ContentType: contentType,
		Title:       bm.Title,
	})
}
