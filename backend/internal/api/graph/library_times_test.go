package graph

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"tsunagu/backend/internal/api/graph/model"
	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

// Each title gets its own times; one never read or with no dated chapters gets none.
func TestMediaLastReadAndLatestChapterSeen(t *testing.T) {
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
		`INSERT INTO media (id, extension_id, external_id, content_type, title)
			VALUES (1, 1, '/one', 'manga', 'One'), (2, 1, '/two', 'manga', 'Two')`,
		`INSERT INTO media_sources (id, media_id, extension_id, package_name, external_id, priority)
			VALUES (1, 1, 1, 'src.a', '/one', 0), (2, 1, 2, 'src.b', '/one-b', 1), (3, 2, 1, 'src.a', '/two', 0)`,
		// Title 1: chapter 12 on the inactive source b was found last and must not count.
		`INSERT INTO chapters (id, media_id, source_id, external_id, number, source_order, first_seen_at) VALUES
			(10, 1, 1, '/one/1', 1, 0, '2026-01-01 00:00:00'),
			(11, 1, 1, '/one/2', 2, 1, '2026-03-01 00:00:00'),
			(12, 1, 2, '/one-b/3', 3, 0, '2026-06-01 00:00:00'),
			(20, 2, 3, '/two/1', 1, 0, NULL)`,
		`INSERT INTO reading_progress (media_id, chapter_id, progress, completed, updated_at) VALUES
			(1, 10, 1, 1, '2026-02-01 00:00:00'),
			(1, 11, 0.5, 0, '2026-04-01 00:00:00')`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	q := sqlcgen.New(conn)
	ctx = WithLoaders(ctx, q)
	r := &mediaResolver{&Resolver{DB: conn, Q: q}}
	one, two := &model.Media{ID: "1"}, &model.Media{ID: "2"}
	day := func(s string) time.Time { tm, _ := time.Parse(time.DateOnly, s); return tm }

	if got, err := r.LastReadAt(ctx, one); err != nil || got == nil || !got.Equal(day("2026-04-01")) {
		t.Fatalf("last read of title 1: %v %v", got, err)
	}
	if got, err := r.LastReadAt(ctx, two); err != nil || got != nil {
		t.Fatalf("title 2 was never read: %v %v", got, err)
	}
	if got, err := r.LatestChapterSeenAt(ctx, one); err != nil || got == nil || !got.Equal(day("2026-03-01")) {
		t.Fatalf("latest chapter seen on title 1's active source: %v %v", got, err)
	}
	if got, err := r.LatestChapterSeenAt(ctx, two); err != nil || got != nil {
		t.Fatalf("title 2 has no dated chapters: %v %v", got, err)
	}
}
