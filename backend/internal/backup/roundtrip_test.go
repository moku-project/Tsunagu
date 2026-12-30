package backup_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"tsunagu/backend/internal/backup"
	"tsunagu/backend/internal/backup/mihonpb"
	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titles"
)

func openTestDB(t *testing.T) *sqlcgen.Queries {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	conn, err := tdb.Open(path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return sqlcgen.New(conn)
}

func mustCreateExtension(t *testing.T, q *sqlcgen.Queries, pkg string, sourceID int64) sqlcgen.Extension {
	t.Helper()
	ctx := context.Background()
	repo, err := q.CreateRepository(ctx, sqlcgen.CreateRepositoryParams{
		IndexUrl:    "https://example.com/" + pkg,
		Name:        sql.NullString{String: pkg, Valid: true},
		ContentType: "manga",
	})
	if err != nil {
		t.Fatalf("create repository: %v", err)
	}
	ext, err := q.UpsertExtension(ctx, sqlcgen.UpsertExtensionParams{
		RepositoryID: repo.ID,
		PackageName:  pkg,
		Name:         "Test Source",
		Version:      "1.0.0",
		ContentType:  "manga",
		Lang:         "en",
		ApkUrl:       "https://example.com/" + pkg + ".apk",
	})
	if err != nil {
		t.Fatalf("upsert extension: %v", err)
	}
	updated, err := q.UpdateExtensionLoadedMeta(ctx, sqlcgen.UpdateExtensionLoadedMetaParams{SupportsLatest: ext.SupportsLatest, BaseUrl: ext.BaseUrl, SourceID: sourceID, ID: ext.ID})
	if err != nil {
		t.Fatalf("set source id: %v", err)
	}
	installed, err := q.MarkExtensionInstalled(ctx, sqlcgen.MarkExtensionInstalledParams{ID: updated.ID})
	if err != nil {
		t.Fatalf("mark installed: %v", err)
	}
	return installed
}

func TestExportImportRoundTrip(t *testing.T) {
	ctx := context.Background()
	srcQ := openTestDB(t)

	ext := mustCreateExtension(t, srcQ, "com.example.test", 123456789)

	media, source, err := titles.ForSource(ctx, srcQ, titles.Listing{
		Extension: ext, ExternalID: "/manga/one-piece", Title: "One Piece",
		Status: "Ongoing", Author: "Oda", WithDetails: true,
	})
	if err != nil {
		t.Fatalf("upsert media: %v", err)
	}
	if _, err := srcQ.AddMediaToLibrary(ctx, media.ID); err != nil {
		t.Fatalf("add to library: %v", err)
	}

	folder, err := srcQ.CreateFolder(ctx, sqlcgen.CreateFolderParams{Name: "Favorites"})
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}
	if err := srcQ.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{MediaID: media.ID, FolderID: folder.ID}); err != nil {
		t.Fatalf("add to folder: %v", err)
	}

	chapter, err := srcQ.CreateChapter(ctx, sqlcgen.CreateChapterParams{
		MediaID:    media.ID,
		SourceID:   source.ID,
		ExternalID: "/manga/one-piece/1",
		Title:      sql.NullString{String: "Romance Dawn", Valid: true},
		Number:     sql.NullFloat64{Float64: 1, Valid: true},
	})
	if err != nil {
		t.Fatalf("create chapter: %v", err)
	}
	if _, err := srcQ.UpsertReadingProgress(ctx, sqlcgen.UpsertReadingProgressParams{
		MediaID:   media.ID,
		ChapterID: chapter.ID,
		Progress:  1,
		Completed: true,
	}); err != nil {
		t.Fatalf("mark chapter read: %v", err)
	}
	if _, err := srcQ.SetChapterBookmarked(ctx, sqlcgen.SetChapterBookmarkedParams{
		Bookmarked: true, ID: chapter.ID, MediaID: media.ID,
	}); err != nil {
		t.Fatalf("bookmark chapter: %v", err)
	}

	acct, err := srcQ.UpsertTrackerAccount(ctx, sqlcgen.UpsertTrackerAccountParams{
		TrackerType: "anilist",
		AccessToken: "token",
		Username:    "tester",
	})
	if err != nil {
		t.Fatalf("upsert tracker account: %v", err)
	}
	if _, err := srcQ.UpsertTrackerLink(ctx, sqlcgen.UpsertTrackerLinkParams{
		MediaID:           media.ID,
		TrackerAccountID:  acct.ID,
		ExternalTrackerID: "999",
		TrackerTitle:      "One Piece",
		RemoteUrl:         "https://anilist.co/manga/999",
		Status:            1,
		LastChapterRead:   1,
		SyncProgress:      true,
	}); err != nil {
		t.Fatalf("upsert tracker link: %v", err)
	}

	b, err := backup.Export(ctx, srcQ)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	filePath := filepath.Join(t.TempDir(), "test.tachibk")
	if err := backup.WriteMihonFile(filePath, b); err != nil {
		t.Fatalf("write mihon file: %v", err)
	}
	b, err = backup.ReadMihonFile(filePath)
	if err != nil {
		t.Fatalf("read mihon file: %v", err)
	}

	if len(b.Manga) != 1 {
		t.Fatalf("expected 1 manga in export, got %d", len(b.Manga))
	}
	if b.Manga[0].Source != 123456789 {
		t.Fatalf("expected source 123456789, got %d", b.Manga[0].Source)
	}
	if len(b.Manga[0].Chapters) != 1 || !b.Manga[0].Chapters[0].Read || !b.Manga[0].Chapters[0].Bookmark {
		t.Fatalf("expected 1 read chapter in export, got %+v", b.Manga[0].Chapters)
	}
	if len(b.Manga[0].Tracking) != 1 || b.Manga[0].Tracking[0].SyncId != 2 {
		t.Fatalf("expected 1 anilist(syncId=2) tracking entry, got %+v", b.Manga[0].Tracking)
	}
	if len(b.Categories) != 1 || b.Categories[0].Name != "Favorites" {
		t.Fatalf("expected 1 category %q, got %+v", "Favorites", b.Categories)
	}

	dstQ := openTestDB(t)
	dstExt := mustCreateExtension(t, dstQ, "com.example.test", 123456789)
	if _, err := dstQ.UpsertTrackerAccount(ctx, sqlcgen.UpsertTrackerAccountParams{
		TrackerType: "anilist",
		AccessToken: "token2",
		Username:    "tester2",
	}); err != nil {
		t.Fatalf("upsert tracker account on dst: %v", err)
	}

	res, err := backup.Import(ctx, dstQ, b)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if res.MangaImported != 1 || res.MangaSkipped != 0 {
		t.Fatalf("unexpected import result: %+v", res)
	}
	if res.TrackingImported != 1 {
		t.Fatalf("expected 1 tracking entry imported, got %d", res.TrackingImported)
	}

	imported, err := dstQ.GetMediaBySource(ctx, sqlcgen.GetMediaBySourceParams{
		PackageName: dstExt.PackageName,
		ExternalID:  "/manga/one-piece",
	})
	if err != nil {
		t.Fatalf("lookup imported media: %v", err)
	}
	if imported.Title != "One Piece" || !imported.AddedAt.Valid {
		t.Fatalf("imported media not favorited/titled correctly: %+v", imported)
	}

	chapters, err := dstQ.ListChaptersByMedia(ctx, imported.ID)
	if err != nil || len(chapters) != 1 {
		t.Fatalf("expected 1 imported chapter, got %d (err=%v)", len(chapters), err)
	}
	if !chapters[0].Bookmarked {
		t.Fatal("imported chapter lost its bookmark")
	}
	progress, err := dstQ.ListReadingProgressByMedia(ctx, imported.ID)
	if err != nil || len(progress) != 1 || !progress[0].Completed {
		t.Fatalf("expected imported chapter to be marked read, got %+v (err=%v)", progress, err)
	}

	folders, err := dstQ.ListFoldersByMediaIDs(ctx, []int64{imported.ID})
	if err != nil || len(folders) != 1 || folders[0].Name != "Favorites" {
		t.Fatalf("expected imported media in Favorites folder, got %+v (err=%v)", folders, err)
	}
}

// Source refreshes and chapter de-duplication must both keep bookmarks.
func TestChapterBookmarkSurvivesRefreshAndMove(t *testing.T) {
	ctx := context.Background()
	q := openTestDB(t)
	ext := mustCreateExtension(t, q, "com.example.bookmarks", 42)
	media, source, err := titles.ForSource(ctx, q, titles.Listing{Extension: ext, ExternalID: "/m", Title: "M"})
	if err != nil {
		t.Fatal(err)
	}
	create := func(id string) sqlcgen.Chapter {
		c, err := q.CreateChapter(ctx, sqlcgen.CreateChapterParams{
			MediaID: media.ID, SourceID: source.ID, ExternalID: id, Number: sql.NullFloat64{Float64: 1, Valid: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := create("/c1")
	if first.Bookmarked {
		t.Fatal("new chapter starts bookmarked")
	}
	if _, err := q.SetChapterBookmarked(ctx, sqlcgen.SetChapterBookmarkedParams{Bookmarked: true, ID: first.ID, MediaID: media.ID}); err != nil {
		t.Fatal(err)
	}
	if again := create("/c1"); again.ID != first.ID || !again.Bookmarked {
		t.Fatalf("refresh dropped the bookmark: %+v", again)
	}
	counts, err := q.CountBookmarkedChaptersByMediaIDs(ctx, []int64{media.ID})
	if err != nil || len(counts) != 1 || counts[0].BookmarkCount != 1 {
		t.Fatalf("bookmark count = %+v (err=%v)", counts, err)
	}
	if _, err := q.SetChapterBookmarked(ctx, sqlcgen.SetChapterBookmarkedParams{Bookmarked: true, ID: first.ID, MediaID: media.ID + 1}); err == nil {
		t.Fatal("bookmarked a chapter through another title")
	}

	second := create("/c2")
	if err := q.MoveChapterBookmark(ctx, sqlcgen.MoveChapterBookmarkParams{FromID: first.ID, ToID: second.ID}); err != nil {
		t.Fatal(err)
	}
	chapters, err := q.ListChaptersByMedia(ctx, media.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range chapters {
		if c.ID == second.ID && !c.Bookmarked {
			t.Fatal("moving chapter state dropped the bookmark")
		}
	}
	if _, err := q.SetChapterBookmarked(ctx, sqlcgen.SetChapterBookmarkedParams{Bookmarked: false, ID: second.ID, MediaID: media.ID}); err != nil {
		t.Fatal(err)
	}
	third := create("/c3")
	if err := q.MoveChapterBookmark(ctx, sqlcgen.MoveChapterBookmarkParams{FromID: second.ID, ToID: third.ID}); err != nil {
		t.Fatal(err)
	}
	for _, c := range mustList(t, q, media.ID) {
		if c.ID == third.ID && c.Bookmarked {
			t.Fatal("moving an unbookmarked chapter set a bookmark")
		}
	}
}

func mustList(t *testing.T, q *sqlcgen.Queries, mediaID int64) []sqlcgen.Chapter {
	t.Helper()
	chapters, err := q.ListChaptersByMedia(context.Background(), mediaID)
	if err != nil {
		t.Fatal(err)
	}
	return chapters
}

func TestARestoredBackupExportsTheSameReadingState(t *testing.T) {
	ctx := context.Background()
	q := openTestDB(t)
	mustCreateExtension(t, q, "com.example.state", 7)
	scanB := "B"
	in := &mihonpb.Backup{
		Categories: []*mihonpb.BackupCategory{
			{Name: "Later", Order: 5},
			{Name: "Empty", Order: 1},
			{Name: "Reading", Order: 3},
		},
		Manga: []*mihonpb.BackupManga{{
			Source: 7, Url: "/m", Title: "M", Favorite: true,
			Categories: []int64{5},
			Chapters: []*mihonpb.BackupChapter{
				{Url: "/c1", Name: "Chapter 1", ChapterNumber: 1, SourceOrder: 4, Read: true},
				{Url: "/c2", Name: "Chapter 2", ChapterNumber: 2, SourceOrder: 3, LastPageRead: 4},
				{Url: "/c3", Name: "Chapter 3", ChapterNumber: 3, SourceOrder: 2},
				{Url: "/c3b", Name: "Chapter 3", ChapterNumber: 3, SourceOrder: 1, Scanlator: &scanB, Read: true},
				{Url: "/c4", Name: "Chapter 4", ChapterNumber: 4, SourceOrder: 0, Read: true},
			},
			History: []*mihonpb.BackupHistory{
				{Url: "/c4", LastRead: 1_700_000_000_000, ReadDuration: 600_000},
				{Url: "/c2", LastRead: 1_700_000_500_000, ReadDuration: 60_000},
			},
		}},
	}
	if _, err := backup.Import(ctx, q, in); err != nil {
		t.Fatal(err)
	}
	out, err := backup.Export(ctx, q)
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, c := range out.Categories {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "Empty,Reading,Later" {
		t.Fatalf("categories = %v, want Empty,Reading,Later", names)
	}
	m := out.Manga[0]
	if len(m.Categories) != 1 || out.Categories[indexOfOrder(out.Categories, m.Categories[0])].Name != "Later" {
		t.Fatalf("title's categories = %v in %v, want Later", m.Categories, out.Categories)
	}
	want := map[string]*mihonpb.BackupChapter{}
	for _, c := range in.Manga[0].Chapters {
		want[c.Url] = c
	}
	for _, c := range m.Chapters {
		w := want[c.Url]
		if c.Read != w.Read || c.LastPageRead != w.LastPageRead {
			t.Errorf("%s: read=%v page=%d, want read=%v page=%d", c.Url, c.Read, c.LastPageRead, w.Read, w.LastPageRead)
		}
	}
	history := map[string]*mihonpb.BackupHistory{}
	for _, h := range m.History {
		history[h.Url] = h
	}
	for _, w := range in.Manga[0].History {
		h := history[w.Url]
		if h == nil || h.LastRead != w.LastRead || h.ReadDuration != w.ReadDuration {
			t.Errorf("history for %s = %+v, want %+v", w.Url, h, w)
		}
	}
	if again, err := backup.Import(ctx, q, out); err != nil || again.MangaImported != 1 {
		t.Fatalf("re-import: %+v, %v", again, err)
	}
	if again, _ := backup.Export(ctx, q); len(again.Manga[0].History) != len(m.History) {
		t.Fatalf("re-importing doubled the history: %d entries, want %d", len(again.Manga[0].History), len(m.History))
	}
}

func indexOfOrder(cats []*mihonpb.BackupCategory, order int64) int {
	for i, c := range cats {
		if c.Order == order {
			return i
		}
	}
	return -1
}
