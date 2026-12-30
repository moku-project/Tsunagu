package sync

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	"tsunagu/backend/internal/chapternum"
	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sandbox"
)

func newChapterIDs(before, after []sqlcgen.Chapter) []int64 {
	if len(before) == 0 {
		return nil
	}
	fresh, stale := diffChapters(before, after)
	replaced := make(map[int64]bool)
	match := chapterMatcher(fresh)
	for _, old := range stale {
		if ch, ok := match(old); ok {
			replaced[ch.ID] = true
		}
	}
	var ids []int64
	for _, ch := range fresh {
		if !replaced[ch.ID] {
			ids = append(ids, ch.ID)
		}
	}
	return ids
}

func diffChapters(before, after []sqlcgen.Chapter) (fresh, stale []sqlcgen.Chapter) {
	known := make(map[string]bool, len(before))
	for _, ch := range before {
		known[ch.ExternalID] = true
	}
	listed := make(map[string]bool, len(after))
	for _, ch := range after {
		listed[ch.ExternalID] = true
		if !known[ch.ExternalID] {
			fresh = append(fresh, ch)
		}
	}
	for _, ch := range before {
		if !listed[ch.ExternalID] {
			stale = append(stale, ch)
		}
	}
	return fresh, stale
}

// pruneStaleChapters moves state off replaced chapters and drops the rest unless downloaded.
func pruneStaleChapters(ctx context.Context, q *sqlcgen.Queries, before, after []sqlcgen.Chapter) error {
	fresh, stale := diffChapters(before, after)
	// Far fewer chapters means the source is more likely failing.
	partial := len(after) < len(before)/2
	match := chapterMatcher(fresh)
	for _, old := range stale {
		if repl, ok := match(old); ok {
			if err := moveChapterState(ctx, q, old.ID, repl.ID); err != nil {
				return fmt.Errorf("move chapter %d to %d: %w", old.ID, repl.ID, err)
			}
		} else if partial {
			continue
		} else if has, err := q.ChapterHasDownload(ctx, old.ID); err != nil {
			return err
		} else if has {
			continue
		}
		if err := q.DeleteChapter(ctx, old.ID); err != nil {
			return fmt.Errorf("delete stale chapter %d: %w", old.ID, err)
		}
	}
	return nil
}

func moveChapterState(ctx context.Context, q *sqlcgen.Queries, from, to int64) error {
	if err := q.MoveChapterProgress(ctx, sqlcgen.MoveChapterProgressParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	if err := q.MoveChapterBookmark(ctx, sqlcgen.MoveChapterBookmarkParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	if err := q.MoveChapterDownloads(ctx, sqlcgen.MoveChapterDownloadsParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	if err := q.MoveChapterPages(ctx, sqlcgen.MoveChapterPagesParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	if err := q.MoveChapterNovelContent(ctx, sqlcgen.MoveChapterNovelContentParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	return q.MoveChapterEpisodeStream(ctx, sqlcgen.MoveChapterEpisodeStreamParams{FromID: from, ToID: to})
}

func chapterMatcher(newChapters []sqlcgen.Chapter) func(sqlcgen.Chapter) (sqlcgen.Chapter, bool) {
	type numScan struct {
		num  float64
		scan string
	}
	byNumScan := make(map[numScan]sqlcgen.Chapter, len(newChapters))
	byNum := make(map[float64]sqlcgen.Chapter, len(newChapters))
	for _, ch := range newChapters {
		n := chapterNumber(ch)
		if n <= 0 {
			continue
		}
		if _, ok := byNum[n]; !ok {
			byNum[n] = ch
		}
		byNumScan[numScan{n, ch.Scanlator}] = ch
	}
	return func(old sqlcgen.Chapter) (sqlcgen.Chapter, bool) {
		n := chapterNumber(old)
		if n <= 0 {
			return sqlcgen.Chapter{}, false
		}
		if ch, ok := byNumScan[numScan{n, old.Scanlator}]; ok {
			return ch, true
		}
		if ch, ok := byNum[n]; ok {
			return ch, true
		}
		return sqlcgen.Chapter{}, false
	}
}

func chapterNumber(ch sqlcgen.Chapter) float64 {
	if ch.Number.Valid && ch.Number.Float64 > 0 {
		return ch.Number.Float64
	}
	if ch.Title.Valid {
		return chapternum.FromTitle(ch.Title.String)
	}
	return 0
}

func (s *Syncer) EnsureChapters(ctx context.Context, sc *sandbox.SupervisedClient, id int64) ([]sqlcgen.Chapter, error) {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil {
		return nil, err
	}
	if m.ChaptersSyncedAt.Valid || !m.ExtensionID.Valid {
		return s.q.ListChaptersByMedia(ctx, id)
	}

	s.runShared(fmt.Sprintf("chapters:%d", id), func() { s.syncChaptersNow(context.Background(), sc, id) })
	return s.q.ListChaptersByMedia(ctx, id)
}

func (s *Syncer) syncChaptersNow(ctx context.Context, sc *sandbox.SupervisedClient, id int64) {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil || m.ChaptersSyncedAt.Valid {
		return
	}
	c, err := sc.Ensure(ctx)
	if err != nil {
		log.Printf("sync chapters media %d: sandbox unavailable: %v", id, err)
		return
	}
	if _, err := s.SyncChapters(ctx, c, id); err != nil {
		log.Printf("sync chapters media %d: %v", id, err)
	}
}

type chapterSummary struct {
	SourceID  string
	Name      string
	Number    float64
	UploadTS  int64
	Scanlator string
}

func (s *Syncer) BackfillChapterNumbers(ctx context.Context) (int, error) {
	rows, err := s.q.ListChaptersMissingNumber(ctx)
	if err != nil {
		return 0, err
	}
	fixed := 0
	for _, r := range rows {
		if !r.Title.Valid {
			continue
		}
		n := chapternum.FromTitle(r.Title.String)
		if n <= 0 {
			continue
		}
		if err := s.q.SetChapterNumber(ctx, sqlcgen.SetChapterNumberParams{
			Number: sql.NullFloat64{Float64: n, Valid: true},
			ID:     r.ID,
		}); err != nil {
			return fixed, err
		}
		fixed++
	}
	return fixed, nil
}

func (s *Syncer) fetchChapterSummaries(ctx context.Context, c *sandbox.Client, packageName, contentType, sourceEntryID string) ([]chapterSummary, error) {
	var summaries []chapterSummary
	switch contentType {
	case contenttype.Anime:
		list, err := c.GetEpisodes(ctx, packageName, sourceEntryID)
		if err != nil {
			return nil, fmt.Errorf("get episodes for %s/%s: %w", packageName, sourceEntryID, err)
		}
		for _, e := range list.Episodes {
			summaries = append(summaries, chapterSummary{
				SourceID: e.SourceEpisodeId, Name: e.Name, Number: e.Number,
				UploadTS: e.UploadTimestamp, Scanlator: e.Scanlator,
			})
		}
	default:
		list, err := c.GetChapters(ctx, packageName, sourceEntryID)
		if err != nil {
			return nil, fmt.Errorf("get chapters for %s/%s: %w", packageName, sourceEntryID, err)
		}
		for _, ch := range list.Chapters {
			summaries = append(summaries, chapterSummary{
				SourceID: ch.SourceChapterId, Name: ch.Name, Number: ch.Number,
				UploadTS: ch.UploadTimestamp, Scanlator: ch.Scanlator,
			})
		}
	}

	if chaptersAreNewestFirst(summaries) {
		for i, j := 0, len(summaries)-1; i < j; i, j = i+1, j-1 {
			summaries[i], summaries[j] = summaries[j], summaries[i]
		}
	}
	return summaries, nil
}

func chaptersAreNewestFirst(s []chapterSummary) bool {
	if len(s) < 2 {
		return false
	}
	asc, desc := 0, 0
	prev, havePrev := 0.0, false
	for _, c := range s {
		if c.Number <= 0 {
			continue
		}
		if havePrev {
			switch {
			case c.Number > prev:
				asc++
			case c.Number < prev:
				desc++
			}
		}
		prev, havePrev = c.Number, true
	}
	if asc != desc {
		return desc > asc
	}
	if a, b := s[0].UploadTS, s[len(s)-1].UploadTS; a > 0 && b > 0 && a != b {
		return a > b
	}
	return true
}

// SyncChapters fetches only the active source's chapters.
func (s *Syncer) SyncChapters(ctx context.Context, c *sandbox.Client, libraryEntryID int64) ([]sqlcgen.Chapter, error) {
	sources, err := s.q.ListMediaSources(ctx, libraryEntryID)
	if err != nil {
		return nil, fmt.Errorf("list sources of media %d: %w", libraryEntryID, err)
	}
	if len(sources) == 0 || sources[0].Kind != "extension" || !sources[0].ExtensionID.Valid {
		return nil, fmt.Errorf("media %d has no extension (extension was removed)", libraryEntryID)
	}
	if err := s.syncSourceChapters(ctx, c, sources[0]); err != nil {
		return nil, err
	}
	if err := s.q.MarkChaptersSynced(ctx, libraryEntryID); err != nil {
		log.Printf("sync: marking chapters synced for media %d failed: %v", libraryEntryID, err)
	}
	return s.q.ListChaptersByMedia(ctx, libraryEntryID)
}

func (s *Syncer) syncSourceChapters(ctx context.Context, c *sandbox.Client, src sqlcgen.MediaSource) error {
	ext, err := s.q.GetExtension(ctx, src.ExtensionID.Int64)
	if err != nil {
		return fmt.Errorf("get extension %d: %w", src.ExtensionID.Int64, err)
	}
	if !ext.Installed {
		return fmt.Errorf("%s isn't installed", ext.Name)
	}
	if ext.ContentType == contenttype.Anime && !src.HasSeasons.Valid {
		// Episodes are worth fetching when details aren't; seasons are learned next time.
		if details, err := c.GetDetails(ctx, ext.PackageName, src.ExternalID); err != nil {
			log.Printf("sync: get details for %s/%s: %v", ext.PackageName, src.ExternalID, err)
		} else if src, err = s.learnSeasons(ctx, src, details); err != nil {
			return err
		}
	}
	if !src.WebUrl.Valid {
		s.fillWebURL(ctx, c, ext.PackageName, src)
	}
	// A series' episodes belong to its seasons, each its own title.
	if src.HasSeasons.Bool {
		return nil
	}
	summaries, err := s.fetchChapterSummaries(ctx, c, ext.PackageName, ext.ContentType, src.ExternalID)
	if err != nil {
		return err
	}
	for i := range summaries {
		summaries[i].Number = chapternum.Resolve(summaries[i].Number, summaries[i].Name)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin chapter sync tx: %w", err)
	}
	defer tx.Rollback()
	qtx := s.q.WithTx(tx)

	existing, err := qtx.ListChaptersBySource(ctx, src.ID)
	if err != nil {
		return fmt.Errorf("list chapters of source %d: %w", src.ID, err)
	}

	chapters := make([]sqlcgen.Chapter, 0, len(summaries))
	for idx, sm := range summaries {
		var uploadedAt sql.NullInt64
		if sm.UploadTS > 0 {
			uploadedAt = sql.NullInt64{Int64: sm.UploadTS / 1000, Valid: true}
		}
		chapter, err := qtx.CreateChapter(ctx, sqlcgen.CreateChapterParams{
			MediaID:     src.MediaID,
			SourceID:    src.ID,
			ExternalID:  sm.SourceID,
			Title:       sql.NullString{String: sm.Name, Valid: sm.Name != ""},
			Number:      sql.NullFloat64{Float64: sm.Number, Valid: true},
			UploadedAt:  uploadedAt,
			SourceOrder: sql.NullInt64{Int64: int64(idx), Valid: true},
			Scanlator:   sm.Scanlator,
		})
		if err != nil {
			return fmt.Errorf("upsert chapter %s: %w", sm.SourceID, err)
		}
		chapters = append(chapters, chapter)
	}

	switch {
	case len(existing) == 0:
		// A source's first chapter list is its backlog, not new releases.
		if err := qtx.ClearChapterFirstSeen(ctx, src.ID); err != nil {
			return fmt.Errorf("clear first-seen of source %d: %w", src.ID, err)
		}
	case len(chapters) > 0:
		if err := pruneStaleChapters(ctx, qtx, existing, chapters); err != nil {
			return err
		}
	}
	if err := qtx.MarkMediaSourceChaptersSynced(ctx, src.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// RecordProgress reports whether this call finished the chapter, so callers react once.
func (s *Syncer) RecordProgress(ctx context.Context, libraryEntryID, chapterID int64, progress float64, completed bool, positionSeconds, durationSeconds *float64) (sqlcgen.ReadingProgress, bool, error) {
	// Check and write share a transaction, so simultaneous completions count once.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sqlcgen.ReadingProgress{}, false, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	wasDone := false
	if completed {
		prev, err := q.ListReadingProgressByChapterIDs(ctx, []int64{chapterID})
		if err != nil {
			return sqlcgen.ReadingProgress{}, false, err
		}
		for _, p := range prev {
			wasDone = wasDone || (p.MediaID == libraryEntryID && p.Completed)
		}
	}
	params := sqlcgen.RecordReadingProgressParams{
		MediaID:   libraryEntryID,
		ChapterID: chapterID,
		Progress:  progress,
		Completed: completed,
	}
	if positionSeconds != nil {
		params.PositionSeconds = sql.NullFloat64{Float64: *positionSeconds, Valid: true}
	}
	if durationSeconds != nil {
		params.DurationSeconds = sql.NullFloat64{Float64: *durationSeconds, Valid: true}
	}
	prog, err := q.RecordReadingProgress(ctx, params)
	if err != nil {
		return sqlcgen.ReadingProgress{}, false, err
	}
	return prog, completed && !wasDone, tx.Commit()
}

func (s *Syncer) MarkChapterRead(ctx context.Context, libraryEntryID, chapterID int64) (sqlcgen.ReadingProgress, bool, error) {
	return s.RecordProgress(ctx, libraryEntryID, chapterID, 1.0, true, nil, nil)
}

// MarkChapter sets the read flag from a chapter list; only reading moves the position.
func (s *Syncer) MarkChapter(ctx context.Context, libraryEntryID, chapterID int64, read bool) (sqlcgen.ReadingProgress, error) {
	if read {
		return s.q.MarkChapterCompleted(ctx, sqlcgen.MarkChapterCompletedParams{MediaID: libraryEntryID, ChapterID: chapterID})
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sqlcgen.ReadingProgress{}, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	if err := q.ClearReadingPage(ctx, chapterID); err != nil {
		return sqlcgen.ReadingProgress{}, err
	}
	prog, err := q.MarkChapterUnread(ctx, sqlcgen.MarkChapterUnreadParams{MediaID: libraryEntryID, ChapterID: chapterID})
	if err != nil {
		return prog, err
	}
	return prog, tx.Commit()
}

// fillWebURL gives a source stored before details carried its page URL one.
func (s *Syncer) fillWebURL(ctx context.Context, c *sandbox.Client, packageName string, src sqlcgen.MediaSource) {
	url, err := c.GetEntryURL(ctx, packageName, src.ExternalID)
	if err != nil || url == "" {
		return
	}
	if err := s.q.SetMediaSourceWebUrl(ctx, sqlcgen.SetMediaSourceWebUrlParams{WebUrl: sql.NullString{String: url, Valid: true}, ID: src.ID}); err != nil {
		log.Printf("sync: store page URL of source %d: %v", src.ID, err)
	}
}
