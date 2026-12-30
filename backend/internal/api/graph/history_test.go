package graph

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/99designs/gqlgen/graphql/handler"

	"tsunagu/backend/internal/api/graph/model"
	"tsunagu/backend/internal/contentfilter"
	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	syncpkg "tsunagu/backend/internal/sync"
)

func TestReadingHistoryThroughGraphQL(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range []string{
		`INSERT INTO repositories (index_url, name) VALUES ('https://example.com/index.json', 'Example')`,
		`INSERT INTO extensions (repository_id, package_name, name, version, content_type, lang, apk_url, installed) VALUES (1, 'example.source', 'Example', '1', 'manga', 'en', 'x.apk', 1)`,
		`INSERT INTO media (id, extension_id, external_id, content_type, title) VALUES (1, 1, '/a', 'manga', 'The Lantern Keeper')`,
		`INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id, title, number) VALUES (10, 1, 1, '/a/1', 'Chapter 1', 1)`,
	} {
		if _, err := conn.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	srv := handler.NewDefaultServer(NewExecutableSchema(Config{Resolvers: &Resolver{DB: conn, Q: sqlcgen.New(conn)}}))
	gql := func(q string) string {
		body, _ := json.Marshal(map[string]string{"query": q})
		req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	out := gql(`mutation { recordReadingSession(input: {id: "s1", mediaId: "1", startChapterId: "10", endChapterId: "10",
		startPage: 1, endPage: 14, startedAt: "2026-11-10T20:00:00Z", endedAt: "2026-11-10T20:25:00Z", durationMs: 1500000, chapters: 1})
		{ id media { title } endChapter { title } endPage durationMs } }`)
	if !strings.Contains(out, `"title":"The Lantern Keeper"`) || !strings.Contains(out, `"endPage":14`) {
		t.Fatalf("record: %s", out)
	}
	out = gql(`mutation { importReadingHistory(source: "moku-1", days: [{date: "2026-11-09", seconds: 600, chapters: 2}],
		sessions: [{id: "old", mediaId: "77", startPage: 0, endPage: 0, startedAt: "2026-11-09T10:00:00Z", endedAt: "2026-11-09T10:10:00Z", durationMs: 600000, chapters: 2}])
		{ imported skipped } }`)
	if !strings.Contains(out, `{"imported":0,"skipped":1}`) {
		t.Fatalf("import: %s", out)
	}
	out = gql(`{ readingSessions(limit: 5) { id } readingStats(timeZone: "UTC") { totalMinutesRead longestStreakDays days { date seconds chapters } } }`)
	if !strings.Contains(out, `"readingSessions":[{"id":"s1"}]`) || !strings.Contains(out, `"totalMinutesRead":35`) || !strings.Contains(out, `"longestStreakDays":2`) {
		t.Fatalf("history and stats: %s", out)
	}
	if out := gql(`{ readingStats(timeZone: "Mars/Olympus") { totalMinutesRead } }`); !strings.Contains(out, "unknown time zone") {
		t.Fatalf("bad time zone: %s", out)
	}
}

// Resume follows reading, re-reads included, and gives way to anything finished or marked after it.
func TestResumePointFollowsReading(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO repositories (index_url, name) VALUES ('https://example.com/index.json', 'Example')`,
		`INSERT INTO extensions (repository_id, package_name, name, version, content_type, lang, apk_url, installed) VALUES (1, 'example.source', 'Example', '1', 'manga', 'en', 'x.apk', 1)`,
		`INSERT INTO media (id, extension_id, external_id, content_type, title) VALUES (1, 1, '/a', 'manga', 'A')`,
		`INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) VALUES (1, 1, 'extension', 1, 'example.source', '/a')`,
		`INSERT INTO chapters (id, media_id, source_id, external_id, number) VALUES (10, 1, 1, '/a/1', 1), (11, 1, 1, '/a/2', 2), (12, 1, 1, '/a/3', 3), (13, 1, 1, '/a/4', 4), (14, 1, 1, '/a/5', 5)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	q := sqlcgen.New(conn)
	sy := syncpkg.New(conn, q, dir, dir)
	// Timestamps are to the second, so each step is moved an hour back before the next.
	age := func() {
		if _, err := conn.ExecContext(ctx, `UPDATE reading_progress SET updated_at = datetime(updated_at, '-1 hour'), position_at = datetime(position_at, '-1 hour')`); err != nil {
			t.Fatal(err)
		}
	}
	read := func(chapter int64, progress float64, page int64) {
		if _, _, err := sy.RecordProgress(ctx, 1, chapter, progress, false, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := q.SetReadingPage(ctx, sqlcgen.SetReadingPageParams{ChapterID: chapter, Page: page}); err != nil {
			t.Fatal(err)
		}
	}
	mark := func(read bool, chapters ...int64) {
		for _, c := range chapters {
			if _, err := sy.MarkChapter(ctx, 1, c, read); err != nil {
				t.Fatal(err)
			}
		}
	}
	expect := func(step string, chapter string, page int32) {
		t.Helper()
		rp, err := resumePoint(ctx, conn, 1)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case chapter == "" && rp != nil:
			t.Fatalf("%s: resume point %+v, want none", step, rp)
		case chapter != "" && (rp == nil || rp.ChapterID != chapter || rp.Page == nil || *rp.Page != page):
			t.Fatalf("%s: resume point %+v, want chapter %s page %d", step, rp, chapter, page)
		}
		age()
	}

	expect("never read", "", 0)
	mark(true, 10, 11, 12, 13)
	expect("marked read", "", 0)
	read(11, 0.5, 3)
	expect("re-reading a read chapter", "11", 3)
	mark(true, 14)
	expect("marked after the re-read", "", 0)
	read(12, 0.2, 2)
	expect("reading again", "12", 2)
	if _, _, err := sy.MarkChapterRead(ctx, 1, 12); err != nil {
		t.Fatal(err)
	}
	expect("finished it", "", 0)
	read(13, 0.4, 5)
	age()
	mark(false, 13)
	expect("marked unread", "", 0)
	var progress float64
	var pages int
	if err := conn.QueryRowContext(ctx, `SELECT progress, (SELECT COUNT(*) FROM reading_pages WHERE chapter_id = 13) FROM reading_progress WHERE chapter_id = 13`).Scan(&progress, &pages); err != nil {
		t.Fatal(err)
	}
	if progress != 0 || pages != 0 {
		t.Fatalf("unread chapter kept progress %v and %d pages", progress, pages)
	}
}

func TestChaptersDoNotCountAsAView(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO repositories (index_url, name) VALUES ('https://example.com/index.json', 'Example')`,
		`INSERT INTO extensions (repository_id, package_name, name, version, content_type, lang, apk_url, installed) VALUES (1, 'example.source', 'Example', '1', 'manga', 'en', 'x.apk', 1)`,
		`INSERT INTO media (id, extension_id, external_id, content_type, title) VALUES (1, 1, '/a', 'manga', 'A')`,
		`INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id, number, source_order) VALUES (10, 1, 1, '/a/1', 1, 0), (11, 1, 1, '/a/2', 2, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	r := &queryResolver{&Resolver{DB: conn, Q: sqlcgen.New(conn)}}
	got, err := r.Chapters(ctx, "1", nil, nil)
	if err != nil || len(got) != 2 || got[0].ExternalID != "/a/1" {
		t.Fatalf("chapters %+v %v", got, err)
	}
	var viewed sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT last_viewed_at FROM media WHERE id = 1`).Scan(&viewed); err != nil || viewed.Valid {
		t.Fatalf("listing chapters counted as a view: %v %v", viewed, err)
	}
}

func TestLibraryCanSkipTheContentFilter(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO repositories (index_url, name) VALUES ('https://example.com/index.json', 'Example')`,
		`INSERT INTO extensions (repository_id, package_name, name, version, content_type, lang, apk_url, installed) VALUES (1, 'example.source', 'Example', '1', 'manga', 'en', 'x.apk', 1)`,
		`INSERT INTO media (id, extension_id, external_id, content_type, title, added_at, content_block_rank) VALUES (1, 1, '/a', 'manga', 'A', CURRENT_TIMESTAMP, NULL), (2, 1, '/b', 'manga', 'B', CURRENT_TIMESTAMP, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	q := sqlcgen.New(conn)
	cf, err := contentfilter.New(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	cf.SetLevel(contentfilter.Moderate)
	r := &queryResolver{&Resolver{DB: conn, Q: q, Cf: cf, Sy: syncpkg.New(conn, q, t.TempDir(), t.TempDir())}}
	filtered, err := r.Library(ctx, nil, nil, nil, nil)
	if err != nil || filtered.Total != 1 {
		t.Fatalf("filtered library %+v %v", filtered, err)
	}
	off := false
	all, err := r.Library(ctx, &model.LibraryFilter{ContentFilter: &off}, nil, nil, nil)
	if err != nil || all.Total != 2 {
		t.Fatalf("unfiltered library %+v %v", all, err)
	}
}
