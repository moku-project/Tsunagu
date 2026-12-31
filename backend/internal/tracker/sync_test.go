package tracker

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

type fakeTracker struct {
	Service
	remote Track
	pushes int
}

func (f *fakeTracker) Key() string  { return "fake" }
func (f *fakeTracker) Name() string { return "Fake" }

func (f *fakeTracker) Refresh(context.Context, Auth, Track) (Track, error) { return f.remote, nil }

func (f *fakeTracker) Push(_ context.Context, _ Auth, t Track) (Track, error) {
	f.pushes++
	t.LastChapterRead = math.Trunc(t.LastChapterRead)
	f.remote = t
	return t, nil
}

func TestSyncKeepsUnreadMarks(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO media (id, external_id, content_type, title, added_at) VALUES (1, '/1', 'manga', 'T', CURRENT_TIMESTAMP)`,
		`INSERT INTO media_sources (id, media_id, kind, package_name, external_id) VALUES (1, 1, 'extension', 'x', '/1')`,
		`INSERT INTO chapters (id, media_id, source_id, external_id, number) VALUES
			(1, 1, 1, '/1', 1), (2, 1, 1, '/2', 2), (3, 1, 1, '/3', 3), (4, 1, 1, '/4', 4), (5, 1, 1, '/5', 5), (6, 1, 1, '/5.5', 5.5)`,
		`INSERT INTO tracker_accounts (id, tracker_type, access_token) VALUES (1, 'fake', 'tok')`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	q := sqlcgen.New(conn)
	fake := &fakeTracker{remote: Track{RemoteID: "r", Status: StatusReading, LastChapterRead: 4}}
	m := NewManager(q, []Service{fake})
	if _, err := m.persist(ctx, 1, 1, fake.remote); err != nil {
		t.Fatal(err)
	}
	read := func() float64 {
		n, _ := m.maxRead(ctx, 1)
		return n
	}

	m.SyncMediaProgress(ctx, 1)
	if got := read(); got != 4 {
		t.Fatalf("pull: read up to %v, want 4", got)
	}

	for _, id := range []int64{3, 4} {
		if _, err := q.MarkChapterUnread(ctx, sqlcgen.MarkChapterUnreadParams{MediaID: 1, ChapterID: id}); err != nil {
			t.Fatal(err)
		}
	}
	m.SyncMediaProgress(ctx, 1)
	if got := read(); got != 2 {
		t.Fatalf("unread chapters were marked read again: read up to %v", got)
	}

	fake.remote.LastChapterRead = 5
	m.SyncMediaProgress(ctx, 1)
	if got := read(); got != 5 {
		t.Fatalf("tracker moved on: read up to %v, want 5", got)
	}

	if _, err := q.MarkChapterCompleted(ctx, sqlcgen.MarkChapterCompletedParams{MediaID: 1, ChapterID: 6}); err != nil {
		t.Fatal(err)
	}
	m.SyncMediaProgress(ctx, 1)
	m.SyncMediaProgress(ctx, 1)
	if fake.pushes != 0 || fake.remote.LastChapterRead != 5 {
		t.Fatalf("chapter 5.5 pushed %d times to %v, want no push", fake.pushes, fake.remote.LastChapterRead)
	}
}
