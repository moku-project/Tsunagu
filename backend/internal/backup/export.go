package backup

import (
	"context"
	"strconv"
	"strings"

	"tsunagu/backend/internal/backup/mihonpb"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titles"
	"tsunagu/backend/internal/tracker"
)

// Keyed by the spellings titles.Status stores; Mihon's "publishing finished" is stored as completed.
var mangaStatusToInt = map[string]int32{
	"ongoing":   1,
	"completed": 2,
	"licensed":  3,
	"cancelled": 5,
	"hiatus":    6,
}

var mangaStatusFromInt = map[int32]string{
	1: "Ongoing",
	2: "Completed",
	3: "Licensed",
	4: "Completed",
	5: "Cancelled",
	6: "Hiatus",
}

// Mihon's own tracker IDs; a tracker missing here is left out of backups.
var trackerKeyToSyncID = map[string]int32{
	tracker.MALKey:     1,
	tracker.AniListKey: 2,
}

func trackerKeyForSyncID(id int32) (string, bool) {
	for key, v := range trackerKeyToSyncID {
		if v == id {
			return key, true
		}
	}
	return "", false
}

func statusToInt(status string) int32 {
	return mangaStatusToInt[strings.ToLower(titles.Status(status))]
}

func Export(ctx context.Context, q *sqlcgen.Queries) (*mihonpb.Backup, error) {
	mediaList, err := q.ListLibraryMediaForExport(ctx)
	if err != nil {
		return nil, err
	}

	accounts, err := q.ListTrackerAccounts(ctx)
	if err != nil {
		return nil, err
	}
	accountTypeByID := make(map[int64]string, len(accounts))
	for _, a := range accounts {
		accountTypeByID[a.ID] = a.TrackerType
	}

	mediaIDs := make([]int64, len(mediaList))
	extIDSet := make(map[int64]struct{})
	for i, m := range mediaList {
		mediaIDs[i] = m.ID
		if m.ExtensionID.Valid {
			extIDSet[m.ExtensionID.Int64] = struct{}{}
		}
	}
	extIDs := make([]int64, 0, len(extIDSet))
	for id := range extIDSet {
		extIDs = append(extIDs, id)
	}
	extensions, err := q.GetExtensionsByIDs(ctx, extIDs)
	if err != nil {
		return nil, err
	}
	extByID := make(map[int64]sqlcgen.Extension, len(extensions))
	sourceIDSeen := make(map[int64]string)
	for _, e := range extensions {
		extByID[e.ID] = e
		if e.SourceID != 0 {
			sourceIDSeen[e.SourceID] = e.Name
		}
	}

	folders, err := q.ListFolders(ctx)
	if err != nil {
		return nil, err
	}
	categoryIndexByFolderID := make(map[int64]int64)
	var categories []*mihonpb.BackupCategory
	for _, f := range folders {
		if f.Kind != "custom" {
			continue
		}
		idx := int64(len(categories))
		categoryIndexByFolderID[f.ID] = idx
		categories = append(categories, &mihonpb.BackupCategory{Name: f.Name, Order: idx, Id: idx})
	}
	folderRows, err := q.ListFoldersByMediaIDs(ctx, mediaIDs)
	if err != nil {
		return nil, err
	}
	foldersByMedia := make(map[int64][]int64)
	for _, row := range folderRows {
		if idx, ok := categoryIndexByFolderID[row.ID]; ok {
			foldersByMedia[row.MediaID] = append(foldersByMedia[row.MediaID], idx)
		}
	}

	genreRows, err := q.ListGenresByMediaIDs(ctx, mediaIDs)
	if err != nil {
		return nil, err
	}
	genresByMedia := make(map[int64][]string)
	for _, row := range genreRows {
		genresByMedia[row.MediaID] = append(genresByMedia[row.MediaID], row.Name)
	}

	descRows, err := q.ListDescriptionsByMediaIDs(ctx, mediaIDs)
	if err != nil {
		return nil, err
	}
	descByMedia := make(map[int64]string, len(descRows))
	for _, row := range descRows {
		descByMedia[row.ID] = row.Description
	}

	trackerLinks, err := q.ListTrackerLinksByMediaIDs(ctx, mediaIDs)
	if err != nil {
		return nil, err
	}
	trackingByMedia := make(map[int64][]sqlcgen.TrackerLink)
	for _, l := range trackerLinks {
		trackingByMedia[l.MediaID] = append(trackingByMedia[l.MediaID], l)
	}

	backupManga := make([]*mihonpb.BackupManga, 0, len(mediaList))
	for _, m := range mediaList {
		var sourceID int64
		if m.ExtensionID.Valid {
			sourceID = extByID[m.ExtensionID.Int64].SourceID
		}

		// A Mihon entry has one source; other sources' read state is mirrored onto it.
		chapters, err := activeSourceChapters(ctx, q, m.ID)
		if err != nil {
			return nil, err
		}
		chapterIDs := make([]int64, len(chapters))
		for i, c := range chapters {
			chapterIDs[i] = c.ID
		}
		var progress []sqlcgen.ReadingProgress
		if len(chapterIDs) > 0 {
			if progress, err = q.ListReadingProgressByChapterIDs(ctx, chapterIDs); err != nil {
				return nil, err
			}
		}
		progressByChapter := make(map[int64]sqlcgen.ReadingProgress, len(progress))
		for _, p := range progress {
			progressByChapter[p.ChapterID] = p
		}
		var pages []sqlcgen.ReadingPage
		if len(chapterIDs) > 0 {
			if pages, err = q.ListReadingPagesByChapterIDs(ctx, chapterIDs); err != nil {
				return nil, err
			}
		}
		pageByChapter := make(map[int64]int64, len(pages))
		for _, p := range pages {
			pageByChapter[p.ChapterID] = p.Page
		}
		urlByChapter := make(map[int64]string, len(chapters))

		bkChapters := make([]*mihonpb.BackupChapter, 0, len(chapters))
		for _, c := range chapters {
			bc := &mihonpb.BackupChapter{
				Url:           c.ExternalID,
				Name:          c.Title.String,
				ChapterNumber: float32(c.Number.Float64),
				SourceOrder:   c.SourceOrder.Int64,
				DateUpload:    c.UploadedAt.Int64 * 1000,
			}
			if c.Scanlator != "" {
				bc.Scanlator = &c.Scanlator
			}
			if p, ok := progressByChapter[c.ID]; ok {
				bc.Read = p.Completed
			}
			if page := pageByChapter[c.ID]; page > 0 && !bc.Read {
				bc.LastPageRead = page - 1
			}
			urlByChapter[c.ID] = c.ExternalID
			bc.Bookmark = c.Bookmarked
			bkChapters = append(bkChapters, bc)
		}

		historyRows, err := q.ListChapterHistoryByMedia(ctx, m.ID)
		if err != nil {
			return nil, err
		}
		var history []*mihonpb.BackupHistory
		for _, h := range historyRows {
			if url, ok := urlByChapter[h.ChapterID.Int64]; ok {
				history = append(history, &mihonpb.BackupHistory{Url: url, LastRead: h.LastRead, ReadDuration: h.ReadDuration})
			}
		}

		var tracking []*mihonpb.BackupTracking
		for _, l := range trackingByMedia[m.ID] {
			trackerType := accountTypeByID[l.TrackerAccountID]
			syncID, ok := trackerKeyToSyncID[trackerType]
			if !ok {
				continue
			}
			remoteID, _ := strconv.ParseInt(l.ExternalTrackerID, 10, 64)
			libID, _ := strconv.ParseInt(l.LibraryID.String, 10, 64)
			tracking = append(tracking, &mihonpb.BackupTracking{
				SyncId:          syncID,
				MediaId:         remoteID,
				LibraryId:       libID,
				TrackingUrl:     l.RemoteUrl,
				Title:           l.TrackerTitle,
				LastChapterRead: float32(l.LastChapterRead),
				TotalChapters:   int32(l.TotalChapters),
				Score:           float32(l.Score),
				Status:          int32(l.Status),
				Private:         l.Private != 0,
			})
		}

		bm := &mihonpb.BackupManga{
			Source:      sourceID,
			Url:         m.ExternalID,
			Title:       m.Title,
			Genre:       genresByMedia[m.ID],
			Status:      statusToInt(m.Status.String),
			Chapters:    bkChapters,
			Categories:  foldersByMedia[m.ID],
			Tracking:    tracking,
			History:     history,
			Favorite:    true,
			Initialized: m.DetailsFetchedAt.Valid,
		}
		if m.Artist.String != "" {
			bm.Artist = &m.Artist.String
		}
		if m.Author.String != "" {
			bm.Author = &m.Author.String
		}
		if d := descByMedia[m.ID]; d != "" {
			bm.Description = &d
		}
		cover := m.CoverPath.String
		if cover != "" {
			bm.ThumbnailUrl = &cover
		}
		if m.AddedAt.Valid {
			bm.DateAdded = m.AddedAt.Time.UnixMilli()
		}
		backupManga = append(backupManga, bm)
	}

	sources := make([]*mihonpb.BackupSource, 0, len(sourceIDSeen))
	for id, name := range sourceIDSeen {
		if id == 0 {
			continue
		}
		sources = append(sources, &mihonpb.BackupSource{Name: name, SourceId: id})
	}

	return &mihonpb.Backup{
		Manga:      backupManga,
		Categories: categories,
		Sources:    sources,
	}, nil
}

func activeSourceChapters(ctx context.Context, q *sqlcgen.Queries, mediaID int64) ([]sqlcgen.Chapter, error) {
	sources, err := q.ListMediaSources(ctx, mediaID)
	if err != nil || len(sources) == 0 {
		return nil, err
	}
	return q.ListChaptersBySource(ctx, sources[0].ID)
}
