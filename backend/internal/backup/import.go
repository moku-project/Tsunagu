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

func deref(s *string) string {
	if s == nil {
		return ""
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

func Import(ctx context.Context, q *sqlcgen.Queries, b *mihonpb.Backup) (ImportResult, error) {
	return importWith(ctx, b, func(fn func(*sqlcgen.Queries) error) error { return fn(q) })
}

// importBatch is how many titles ImportDB commits at a time.
const importBatch = 25

// ImportDB imports in batched transactions so no title is left half imported.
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

func importWith(ctx context.Context, b *mihonpb.Backup, inTx func(func(*sqlcgen.Queries) error) error) (ImportResult, error) {
	var res ImportResult
	var lk *lookups
	err := inTx(func(q *sqlcgen.Queries) error {
		var err error
		lk, err = importSetup(ctx, q, b, &res)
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
				if err := importManga(ctx, q, bm, lk, &batch); err != nil {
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

type lookups struct {
	extBySourceID map[int64]sqlcgen.Extension
	accountByType map[string]sqlcgen.TrackerAccount
	catFolderID   map[int64]int64
	sourceName    map[int64]string
}

func importSetup(ctx context.Context, q *sqlcgen.Queries, b *mihonpb.Backup, res *ImportResult) (*lookups, error) {

	extensions, err := q.ListInstalledExtensionsWithSourceID(ctx)
	if err != nil {
		return nil, err
	}
	extBySourceID := make(map[int64]sqlcgen.Extension, len(extensions))
	for _, e := range extensions {
		extBySourceID[e.SourceID] = e
	}

	accounts, err := q.ListTrackerAccounts(ctx)
	if err != nil {
		return nil, err
	}
	accountByType := make(map[string]sqlcgen.TrackerAccount, len(accounts))
	for _, a := range accounts {
		accountByType[a.TrackerType] = a
	}

	// A title names its categories by their order, as Mihon restores them.
	catFolderID := make(map[int64]int64, len(b.Categories))
	for _, c := range b.Categories {
		existing, err := q.GetCustomFolderByName(ctx, c.Name)
		if err == nil {
			catFolderID[c.Order] = existing.ID
			continue
		}
		if err != sql.ErrNoRows {
			return nil, err
		}
		created, err := q.CreateFolder(ctx, sqlcgen.CreateFolderParams{Name: c.Name})
		if err != nil {
			return nil, err
		}
		if _, err := q.SetFolderSortOrder(ctx, sqlcgen.SetFolderSortOrderParams{SortOrder: c.Order, ID: created.ID}); err != nil {
			return nil, err
		}
		catFolderID[c.Order] = created.ID
		res.CategoriesImported++
	}

	sourceName := make(map[int64]string, len(b.Sources))
	for _, s := range b.Sources {
		sourceName[s.SourceId] = s.Name
	}
	return &lookups{extBySourceID, accountByType, catFolderID, sourceName}, nil
}

func importManga(ctx context.Context, q *sqlcgen.Queries, bm *mihonpb.BackupManga, lk *lookups, res *ImportResult) error {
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
		ext, ok := lk.extBySourceID[bm.Source]
		if !ok {
			source := lk.sourceName[bm.Source]
			if source == "" {
				source = strconv.FormatInt(bm.Source, 10)
			}
			res.MangaSkipped++
			res.Warnings = append(res.Warnings, fmt.Sprintf("skipped %q: source %s isn't installed", bm.Title, source))
			return nil
		}
		// A language the backup reads from is one to browse too.
		if !ext.Enabled {
			if err := q.EnableExtension(ctx, ext.ID); err != nil {
				return err
			}
			ext.Enabled = true
			lk.extBySourceID[bm.Source] = ext
		}

		// An entry that is already a source of a title (even a fallback one) lands on that title.
		m, src, err := titles.ForSource(ctx, q, titles.Listing{
			Extension:   ext,
			ExternalID:  bm.Url,
			Title:       bm.Title,
			CoverURL:    deref(bm.ThumbnailUrl),
			Description: deref(bm.Description),
			Status:      mangaStatusFromInt[bm.Status],
			Author:      deref(bm.Author),
			Artist:      deref(bm.Artist),
			Genres:      bm.Genre,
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
		folderID, ok := lk.catFolderID[catIdx]
		if !ok {
			continue
		}
		if err := q.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{MediaID: media.ID, FolderID: folderID}); err != nil {
			return err
		}
	}

	chapterByURL := make(map[string]int64, len(bm.Chapters))
	for _, bc := range bm.Chapters {
		ch, err := q.CreateChapter(ctx, sqlcgen.CreateChapterParams{
			MediaID:     media.ID,
			SourceID:    source.ID,
			ExternalID:  bc.Url,
			Title:       nullString(bc.Name),
			Number:      sql.NullFloat64{Float64: chapternum.Resolve(float64(bc.ChapterNumber), bc.Name), Valid: true},
			UploadedAt:  sql.NullInt64{Int64: bc.DateUpload / 1000, Valid: bc.DateUpload > 0},
			SourceOrder: sql.NullInt64{Int64: bc.SourceOrder, Valid: true},
			Scanlator:   deref(bc.Scanlator),
		})
		if err != nil {
			return err
		}
		chapterByURL[bc.Url] = ch.ID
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
		} else if bc.LastPageRead > 0 {
			if _, err := q.RecordReadingProgress(ctx, sqlcgen.RecordReadingProgressParams{MediaID: media.ID, ChapterID: ch.ID}); err != nil {
				return err
			}
			// Mihon counts pages from 0, Moku from 1.
			if err := q.SetReadingPage(ctx, sqlcgen.SetReadingPageParams{ChapterID: ch.ID, Page: bc.LastPageRead + 1}); err != nil {
				return err
			}
		}
	}

	for _, bh := range bm.History {
		chID, ok := chapterByURL[bh.Url]
		if !ok || bh.LastRead <= 0 {
			continue
		}
		if err := q.ImportChapterHistory(ctx, sqlcgen.ImportChapterHistoryParams{
			ID:         fmt.Sprintf("mihon-%d-%d", chID, bh.LastRead),
			MediaID:    media.ID,
			ChapterID:  sql.NullInt64{Int64: chID, Valid: true},
			StartedAt:  bh.LastRead - max(0, bh.ReadDuration),
			EndedAt:    bh.LastRead,
			DurationMs: max(0, bh.ReadDuration),
		}); err != nil {
			return err
		}
		if err := q.SetReadingProgressTime(ctx, sqlcgen.SetReadingProgressTimeParams{ReadAtMs: bh.LastRead, ChapterID: chID}); err != nil {
			return err
		}
	}

	for _, bt := range bm.Tracking {
		trackerType, ok := trackerKeyForSyncID(bt.SyncId)
		if !ok {
			continue
		}
		acct, ok := lk.accountByType[trackerType]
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

// NULL extension_id never conflicts in SQLite, so dedupe local rows by external_id.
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
