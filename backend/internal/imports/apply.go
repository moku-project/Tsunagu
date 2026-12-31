package imports

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/titles"
)

// What happened to an item when the import ran.
const (
	OutcomeImported    = "imported"
	OutcomeMerged      = "merged"       // added to a title already in the library
	OutcomeTrackerOnly = "tracker_only" // kept with its tracking; a source can be attached later
	OutcomeSkipped     = "skipped"
	OutcomeFailed      = "failed"
)

type result struct {
	outcome string
	mediaID int64
	note    string
}

func (r *runner) importItem(ctx context.Context, e Entry, pl plan) (result, error) {
	switch pl.kind {
	case PlanSkip:
		return result{outcome: OutcomeSkipped, note: pl.detail}, nil

	case PlanReady:
		var m sqlcgen.Medium
		var src sqlcgen.MediaSource
		var err error
		if e.Source.ID == mihonLocalSource {
			m, src, err = r.localTitle(ctx, e)
		} else {
			var ext sqlcgen.Extension
			if ext, err = r.enabled(ctx, e.Source.ID); err == nil {
				m, src, err = r.s.titles.ForSource(ctx, listing(ext, e))
			}
		}
		if err != nil {
			return result{}, err
		}
		note, err := r.restore(ctx, m.ID, &src, e)
		return result{outcome: OutcomeImported, mediaID: m.ID, note: note}, err

	case PlanLibrary:
		var src *sqlcgen.MediaSource
		if e.Source != nil {
			if ext, ok := r.p.installed[e.Source.ID]; ok {
				attached, err := r.s.titles.Attach(ctx, pl.mediaID, listing(ext, e), false)
				if err != nil && !errors.Is(err, titles.ErrKindMismatch) {
					return result{}, err
				}
				if err == nil {
					src = &attached
				}
			}
		}
		note, err := r.restore(ctx, pl.mediaID, src, e)
		return result{outcome: OutcomeMerged, mediaID: pl.mediaID, note: note}, err
	}

	h, err := r.find(ctx, e)
	if err != nil {
		return result{}, err
	}
	if h != nil {
		m, _, err := r.s.titles.ForSource(ctx, titles.Listing{
			Extension: h.ext, ExternalID: h.entry.SourceEntryId, Title: h.entry.Title,
			CoverURL: h.entry.CoverUrl, Genres: h.entry.Genres,
		})
		if err != nil {
			return result{}, err
		}
		if c, err := r.client(ctx); err == nil {
			if _, err := r.s.sy.SyncChapters(ctx, c, m.ID); err != nil {
				log.Printf("import: chapters of %q on %s: %v", e.Title, h.ext.Name, err)
			}
		}
		note, err := r.restore(ctx, m.ID, nil, e)
		if err != nil {
			return result{}, err
		}
		return result{outcome: OutcomeImported, mediaID: m.ID, note: joinNotes(fmt.Sprintf("found on %s", h.ext.Name), note)}, nil
	}
	if r.keepUnmatched && len(e.Tracks) > 0 {
		m, err := r.trackerOnly(ctx, e)
		if err != nil {
			return result{}, err
		}
		note, err := r.restore(ctx, m.ID, nil, e)
		return result{outcome: OutcomeTrackerOnly, mediaID: m.ID, note: note}, err
	}
	return result{outcome: OutcomeSkipped, note: "no source has it"}, nil
}

func listing(ext sqlcgen.Extension, e Entry) titles.Listing {
	return titles.Listing{
		Extension: ext, ExternalID: e.Source.URL, Title: e.Title, CoverURL: e.Cover,
		Description: e.Description, Status: e.Status, Author: e.Author, Artist: e.Artist,
		Genres: e.Genres, WithDetails: true,
	}
}

// localTitle is the local-source title a backup entry names; local rows dedupe by external ID.
func (r *runner) localTitle(ctx context.Context, e Entry) (sqlcgen.Medium, sqlcgen.MediaSource, error) {
	var m sqlcgen.Medium
	var src sqlcgen.MediaSource
	err := r.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		m, err = q.GetLocalMediaByExternalID(ctx, e.Source.URL)
		if errors.Is(err, sql.ErrNoRows) {
			m, err = q.CreateLocalMedia(ctx, sqlcgen.CreateLocalMediaParams{ExternalID: e.Source.URL, ContentType: e.ContentType, Title: e.Title})
		}
		if err != nil {
			return err
		}
		src, err = titles.EnsureLocalSource(ctx, q, m)
		return err
	})
	return m, src, err
}

// trackerOnly is a title known only by its tracker, kept until a source is attached.
func (r *runner) trackerOnly(ctx context.Context, e Entry) (sqlcgen.Medium, error) {
	t := e.Tracks[0]
	externalID := t.Tracker + ":" + t.RemoteID
	var m sqlcgen.Medium
	err := r.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		existing, err := q.GetLocalMediaByExternalID(ctx, externalID)
		switch {
		case err == nil && existing.ExtensionName == localsource.ExtensionName:
			return fmt.Errorf("%s is already a local title's ID", externalID)
		case err == nil:
			m = existing
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		m, err = q.CreateSourcelessMedia(ctx, sqlcgen.CreateSourcelessMediaParams{
			ExtensionName: r.s.tk.Name(t.Tracker), ExternalID: externalID, ContentType: e.ContentType,
			Title: e.Title, CoverPath: sql.NullString{String: e.Cover, Valid: e.Cover != ""},
		})
		return err
	})
	return m, err
}

// restore puts the entry's library state on the title: folders, chapters read, history and tracking.
// With src, the backup's chapters are that source's own; otherwise read state carries over by number.
func (r *runner) restore(ctx context.Context, mediaID int64, src *sqlcgen.MediaSource, e Entry) (string, error) {
	var notes []string
	err := r.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.AddMediaToLibrary(ctx, mediaID); err != nil {
			return err
		}
		for _, name := range e.Folders {
			id, err := r.folder(ctx, q, name)
			if err != nil {
				return err
			}
			if err := q.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{MediaID: mediaID, FolderID: id}); err != nil {
				return err
			}
		}
		if src != nil {
			if err := restoreChapters(ctx, q, mediaID, src.ID, e); err != nil {
				return err
			}
		}
		if src == nil || src.Priority != 0 {
			if err := markByNumber(ctx, q, mediaID, e); err != nil {
				return err
			}
		}
		if err := pullProgress(ctx, q, mediaID, e.Tracks); err != nil {
			return err
		}
		var err error
		notes, err = r.linkTracks(ctx, q, mediaID, e.Tracks)
		return err
	})
	return joinNotes(notes...), err
}

// enabled is the source's extension, switched on: languages a backup reads from are browsed too.
func (r *runner) enabled(ctx context.Context, sourceID int64) (sqlcgen.Extension, error) {
	ext := r.p.installed[sourceID]
	if ext.Enabled {
		return ext, nil
	}
	if err := r.s.q.EnableExtension(ctx, ext.ID); err != nil {
		return ext, err
	}
	ext.Enabled = true
	r.p.installed[sourceID] = ext
	return ext, nil
}

// makeFolders creates the backup's folders in its order before any title lands in one.
func (r *runner) makeFolders(ctx context.Context, job sqlcgen.ImportJob) error {
	var folders []Folder
	_ = json.Unmarshal([]byte(job.Folders), &folders)
	for _, f := range folders {
		if _, err := r.s.q.GetCustomFolderByName(ctx, f.Name); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		created, err := r.s.q.CreateFolder(ctx, sqlcgen.CreateFolderParams{Name: f.Name})
		if err != nil {
			return err
		}
		if _, err := r.s.q.SetFolderSortOrder(ctx, sqlcgen.SetFolderSortOrderParams{SortOrder: f.Order, ID: created.ID}); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) folder(ctx context.Context, q *sqlcgen.Queries, name string) (int64, error) {
	if id, ok := r.folders[name]; ok {
		return id, nil
	}
	f, err := q.GetCustomFolderByName(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		f, err = q.CreateFolder(ctx, sqlcgen.CreateFolderParams{Name: name})
	}
	if err != nil {
		return 0, err
	}
	r.folders[name] = f.ID
	return f.ID, nil
}

func restoreChapters(ctx context.Context, q *sqlcgen.Queries, mediaID, sourceID int64, e Entry) error {
	byURL := make(map[string]int64, len(e.Chapters))
	for _, bc := range e.Chapters {
		ch, err := q.CreateChapter(ctx, sqlcgen.CreateChapterParams{
			MediaID: mediaID, SourceID: sourceID, ExternalID: bc.URL,
			Title:       sql.NullString{String: bc.Name, Valid: bc.Name != ""},
			Number:      sql.NullFloat64{Float64: bc.Number, Valid: true},
			UploadedAt:  sql.NullInt64{Int64: bc.Uploaded, Valid: bc.Uploaded > 0},
			SourceOrder: sql.NullInt64{Int64: bc.Order, Valid: true},
			Scanlator:   bc.Scanlator,
		})
		if err != nil {
			return err
		}
		byURL[bc.URL] = ch.ID
		if err := chapterState(ctx, q, mediaID, ch.ID, bc); err != nil {
			return err
		}
	}
	for _, h := range e.History {
		chID, ok := byURL[h.URL]
		if !ok {
			continue
		}
		if err := q.ImportChapterHistory(ctx, sqlcgen.ImportChapterHistoryParams{
			ID: fmt.Sprintf("mihon-%d-%d", chID, h.LastRead), MediaID: mediaID,
			ChapterID: sql.NullInt64{Int64: chID, Valid: true},
			StartedAt: h.LastRead - h.Duration, EndedAt: h.LastRead, DurationMs: h.Duration,
		}); err != nil {
			return err
		}
		if err := q.SetReadingProgressTime(ctx, sqlcgen.SetReadingProgressTimeParams{ReadAtMs: h.LastRead, ChapterID: chID}); err != nil {
			return err
		}
	}
	return nil
}

func chapterState(ctx context.Context, q *sqlcgen.Queries, mediaID, chapterID int64, bc Chapter) error {
	if bc.Bookmark {
		if _, err := q.SetChapterBookmarked(ctx, sqlcgen.SetChapterBookmarkedParams{Bookmarked: true, ID: chapterID, MediaID: mediaID}); err != nil {
			return err
		}
	}
	switch {
	case bc.Read:
		_, err := q.MarkChapterCompleted(ctx, sqlcgen.MarkChapterCompletedParams{MediaID: mediaID, ChapterID: chapterID})
		return err
	case bc.LastPage > 0:
		if _, err := q.RecordReadingProgress(ctx, sqlcgen.RecordReadingProgressParams{MediaID: mediaID, ChapterID: chapterID}); err != nil {
			return err
		}
		return q.SetReadingPage(ctx, sqlcgen.SetReadingPageParams{ChapterID: chapterID, Page: bc.LastPage})
	}
	return nil
}

// markByNumber carries read and bookmarked chapters to the active source's chapters of the same number.
func markByNumber(ctx context.Context, q *sqlcgen.Queries, mediaID int64, e Entry) error {
	byNumber := map[float64]Chapter{}
	for _, bc := range e.Chapters {
		if bc.Number > 0 && (bc.Read || bc.Bookmark) {
			byNumber[bc.Number] = bc
		}
	}
	if len(byNumber) == 0 {
		return nil
	}
	chapters, err := q.ListChaptersByMedia(ctx, mediaID)
	if err != nil {
		return err
	}
	for _, ch := range chapters {
		if bc, ok := byNumber[ch.Number.Float64]; ok && ch.Number.Valid {
			bc.LastPage = 0
			if err := chapterState(ctx, q, mediaID, ch.ID, bc); err != nil {
				return err
			}
		}
	}
	return nil
}

// pullProgress marks chapters read up to the furthest any tracker says, as a tracker sync would.
func pullProgress(ctx context.Context, q *sqlcgen.Queries, mediaID int64, tracks []Track) error {
	progress := 0.0
	for _, t := range tracks {
		progress = max(progress, t.Progress)
	}
	if progress <= 0 {
		return nil
	}
	return q.MarkChaptersReadUpToNumber(ctx, sqlcgen.MarkChaptersReadUpToNumberParams{
		MediaID: mediaID, UpTo: sql.NullFloat64{Float64: progress, Valid: true},
	})
}

// linkTracks keeps the entry's tracking for trackers the user is logged into.
func (r *runner) linkTracks(ctx context.Context, q *sqlcgen.Queries, mediaID int64, tracks []Track) ([]string, error) {
	var notes []string
	for _, t := range tracks {
		acct, ok := r.accounts[t.Tracker]
		if !ok {
			notes = append(notes, fmt.Sprintf("not logged into %s, tracking left out", r.s.tk.Name(t.Tracker)))
			continue
		}
		if _, err := q.UpsertTrackerLink(ctx, sqlcgen.UpsertTrackerLinkParams{
			MediaID: mediaID, TrackerAccountID: acct.ID, ExternalTrackerID: t.RemoteID,
			LibraryID:    sql.NullString{String: t.LibraryID, Valid: t.LibraryID != ""},
			TrackerTitle: t.Title, RemoteUrl: t.URL, Status: int64(t.Status),
			LastChapterRead: t.Progress, TotalChapters: int64(t.Total), Score: t.Score,
			StartedAt: nullTime(t.Started), FinishedAt: nullTime(t.Finished),
			Private: b2i(t.Private), SyncProgress: true,
		}); err != nil {
			return nil, err
		}
	}
	return notes, nil
}
