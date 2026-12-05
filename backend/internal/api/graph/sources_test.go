package graph

import (
	"context"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

// A client that reads a title through one of its sources (Moku on Android reads through extensions on
// the phone) asks for that source's chapters and progress, not the title's chapter list.
func TestChaptersAndProgressOfOneSource(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO repositories (id, index_url) VALUES (1, 'https://example.com/index.json')`,
		`INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed)
			VALUES (1, 1, 'src.a', 'A', '1', 'manga', 'en', 'a.apk', 1), (2, 1, 'src.b', 'B', '1', 'manga', 'en', 'b.apk', 1)`,
		`INSERT INTO media (id, extension_id, external_id, content_type, title) VALUES (1, 1, '/a', 'manga', 'T')`,
		`INSERT INTO media_sources (id, media_id, extension_id, package_name, external_id, priority)
			VALUES (1, 1, 1, 'src.a', '/a', 0), (2, 1, 2, 'src.b', '/b', 1)`,
		`INSERT INTO chapters (id, media_id, source_id, external_id, number, source_order)
			VALUES (10, 1, 1, '/a/1', 1, 0), (20, 1, 2, '/b/1', 1, 0), (21, 1, 2, '/b/2', 2, 1)`,
		// Read on source a's chapter 1, and on source b's chapter 2 (read through b on a phone).
		`INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (1, 10, 1, 1), (1, 21, 1, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	q := sqlcgen.New(conn)
	r := &queryResolver{&Resolver{DB: conn, Q: q}}
	b, entry := "src.b", "/b"

	title, err := r.Chapters(ctx, "1", nil, nil)
	if err != nil || len(title) != 1 || title[0].ExternalID != "/a/1" {
		t.Fatalf("title chapter list (the active source's): %+v %v", title, err)
	}
	onB, err := r.Chapters(ctx, "1", &b, &entry)
	if err != nil || len(onB) != 2 || onB[0].ExternalID != "/b/1" || onB[0].SourceID != "2" {
		t.Fatalf("source b's chapters: %+v %v", onB, err)
	}
	progress, err := r.ReadingProgress(ctx, "1", &b, &entry)
	if err != nil || len(progress) != 1 || progress[0].ChapterID != "21" || !progress[0].Completed {
		t.Fatalf("source b's progress: %+v %v", progress, err)
	}
	onTitle, err := r.ReadingProgress(ctx, "1", nil, nil)
	if err != nil || len(onTitle) != 1 || onTitle[0].ChapterID != "10" {
		t.Fatalf("title progress (the active source's): %+v %v", onTitle, err)
	}
	other := "/not-this-title"
	if got, err := r.Chapters(ctx, "1", &b, &other); err != nil || len(got) != 0 {
		t.Fatalf("an entry that isn't a source of the title: %+v %v", got, err)
	}
}
