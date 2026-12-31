package backup_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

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

// Source refreshes and chapter dedupe both keep bookmarks.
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
