package dataset

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/metadata"
)

func TestGuardGivesUpOnSlowOrMeteredConnections(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g := &guard{w: watch{metered: true, speed: true}, size: 200 << 20, start: start, metered: func() bool { return false }}
	g.read = 1 << 20
	if err := g.check(start.Add(probeTime / 2)); err != nil {
		t.Errorf("judged before the probe ended: %v", err)
	}
	if err := g.check(start.Add(probeTime)); err != errSlow {
		t.Errorf("1 MB in %s of 200 MB: %v, want ErrSlow", probeTime, err)
	}
	g.read = 50 << 20
	if err := g.check(start.Add(probeTime)); err != nil {
		t.Errorf("50 MB in %s of 200 MB: %v, want it to carry on", probeTime, err)
	}
	g.metered = func() bool { return true }
	if err := g.check(start.Add(probeTime)); err != errMetered {
		t.Errorf("after switching to a hotspot: %v, want ErrMetered", err)
	}
	g.w = watch{}
	g.read = 1
	if err := g.check(start.Add(probeTime)); err != nil {
		t.Errorf("a forced download gave up: %v", err)
	}
}

func TestCreatorsAgreeOnAWholeNameOrTwoParts(t *testing.T) {
	cases := []struct {
		ours, theirs string
		agree        bool
	}{
		{"Yun Hyun-Seok", "Hyun-Seok Yun", true},
		{"Greenkyrin, Mak Ellaha", "Green Kyrin", true},
		{"Kaku, Yuuji", "Yuuji Kaku", true},
		{"Chugong (Story), DUBU (Art)", "Chugong", true},
		{"Er Mu", "Er Mu", true},
		{"Fanqi Comics, Sanfan Bear X Zhaoxiayi", "Zhaoxiayi", true},
		{"Kim Dokja", "Kim Sooyoung", false},
		{"Toy Car", "Toika", false},
		{"", "Kim Dokja", false},
		{"Unknown", "Unknown", false},
	}
	for _, c := range cases {
		if got := creatorsOf(c.ours).agree(creatorsOf(c.theirs)); got != c.agree {
			t.Errorf("%q against %q: agree = %v, want %v", c.ours, c.theirs, got, c.agree)
		}
	}
}

func TestAFailedTryWaitsBeforeTheNext(t *testing.T) {
	now := time.Now()
	every := 30 * 24 * time.Hour
	if due := (Status{Every: every}).nextDue(); due.After(now) {
		t.Errorf("never imported: due %v, want now", due)
	}
	stale := Status{Every: every, ImportedAt: now.Add(-40 * 24 * time.Hour), AttemptedAt: now.Add(-time.Hour)}
	if due := stale.nextDue(); !due.Equal(stale.AttemptedAt.Add(retryAfter)) {
		t.Errorf("tried an hour ago: due %v, want %v", due, stale.AttemptedAt.Add(retryAfter))
	}
	fresh := Status{Every: every, ImportedAt: now, AttemptedAt: now}
	if due := fresh.nextDue(); !due.Equal(now.Add(every)) {
		t.Errorf("just imported: due %v, want in %s", due, every)
	}
}

func linkOf(t *testing.T, conn *sql.DB, mediaID int64) string {
	t.Helper()
	var id string
	err := conn.QueryRow(`SELECT provider_id FROM metadata_links WHERE media_id = ? AND provider = 'test'`, mediaID).Scan(&id)
	if err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	return id
}

func TestImportLeavesTitlesChangedMeanwhileAlone(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`
		INSERT INTO media (id, external_id, content_type, title, added_at) VALUES
			(1, 'a', 'manga', 'Picked Meanwhile', CURRENT_TIMESTAMP),
			(2, 'b', 'manga', 'Unlinked Meanwhile', CURRENT_TIMESTAMP),
			(3, 'c', 'manga', 'Locked Meanwhile', CURRENT_TIMESTAMP),
			(4, 'd', 'manga', 'Deleted Meanwhile', CURRENT_TIMESTAMP),
			(5, 'e', 'manga', 'Untouched', CURRENT_TIMESTAMP);
		INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (3, 'test', '10', 0.9, 0);
	`); err != nil {
		t.Fatal(err)
	}
	// What the import read before anyone changed anything.
	ours := map[int64]*title{1: {id: 1}, 2: {id: 2}, 3: {id: 3, stored: "10", current: 10}, 4: {id: 4}, 5: {id: 5}}
	chosen := map[int64]choice{1: {entry: 10, confidence: 0.95}, 2: {entry: 10, confidence: 0.95}, 4: {entry: 10, confidence: 0.95}, 5: {entry: 10, confidence: 0.95}}
	matches := map[int64]metadata.Candidate{10: {Provider: "test", ProviderID: "10", PrimaryTitle: "Ten"}}
	if _, err := conn.Exec(`
		INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (1, 'test', '20', 1, 1);
		INSERT INTO metadata_dismissed (media_id, provider) VALUES (2, 'test');
		UPDATE metadata_links SET locked = 1 WHERE media_id = 3;
		DELETE FROM media WHERE id = 4;
	`); err != nil {
		t.Fatal(err)
	}

	res, err := write(context.Background(), conn, "test", ours, chosen, []int64{3}, matches)
	if err != nil {
		t.Fatal(err)
	}
	for id, w := range map[int64]string{1: "20", 2: "", 3: "10", 5: "10"} {
		if got := linkOf(t, conn, id); got != w {
			t.Errorf("title %d matched %q, want %q", id, got, w)
		}
	}
	if res.Matched != 1 || res.Removed != 0 {
		t.Errorf("result %+v, want only the untouched title counted", res)
	}
}

// hangingDownload never finds a file until its context ends.
type hangingDownload struct{ asked chan struct{} }

func (hangingDownload) Every() time.Duration { return time.Hour }

func (h hangingDownload) Latest(ctx context.Context, _ *http.Client) (metadata.File, error) {
	close(h.asked)
	<-ctx.Done()
	return metadata.File{}, ctx.Err()
}

func (hangingDownload) Unpack(context.Context, io.Reader, string) (metadata.Dump, error) {
	return nil, errors.New("never reached")
}

func (hangingDownload) Open(context.Context, string) (metadata.Dump, error) {
	return nil, errors.New("never reached")
}

func TestSwitchingASourceOffStopsItsImport(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	var on atomic.Bool
	on.Store(true)
	dl := hangingDownload{asked: make(chan struct{})}
	im := New(conn, t.TempDir(), metadata.Source{Key: "test", Download: dl}, Settings{
		Enabled: func() (bool, error) { return on.Load(), nil }, AllowMetered: func() bool { return true }, Keep: func() (bool, error) { return false, nil },
	}, nil)
	done := make(chan time.Duration)
	go func() { done <- im.pass(context.Background(), true) }()
	<-dl.asked
	on.Store(false)
	im.Wake(context.Background())
	select {
	case next := <-done:
		if next != time.Hour || im.Status(context.Background()).Running {
			t.Errorf("after switching off: next look in %s, running %v", next, im.Status(context.Background()).Running)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the import kept going after its source was switched off")
	}
	if st := im.Status(context.Background()); st.Error != "" {
		t.Errorf("a stop was recorded as a failure: %q", st.Error)
	}
}

func TestWakingADueSourceReadsAsRunningAndAskingAgainQueuesNothing(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	im := New(conn, t.TempDir(), metadata.Source{Key: "test", Download: hangingDownload{asked: make(chan struct{})}}, Settings{
		Enabled: func() (bool, error) { return true, nil }, AllowMetered: func() bool { return true }, Keep: func() (bool, error) { return false, nil },
	}, nil)
	ctx := context.Background()
	im.Wake(ctx)
	if !im.Status(ctx).Running {
		t.Fatal("a never-imported source read as idle right after being switched on")
	}
	im.RunNow()
	if im.forced.Load() {
		t.Error("asking to update during an import queued a second one")
	}
}

// fakeDump holds a few entries in memory, named by the dump.
type fakeDump struct{ names map[int64][]string }

func (d fakeDump) Names(_ context.Context, fn func(int64, string, bool)) error {
	for e, names := range d.names {
		for i, n := range names {
			fn(e, n, i == 0)
		}
	}
	return nil
}

func (fakeDump) AniList(context.Context, func(int64, int64)) error { return nil }
func (fakeDump) Find(context.Context, string) (int64, error)       { return 0, nil }

func (d fakeDump) Entries(_ context.Context, ids []int64) (map[int64]metadata.Entry, error) {
	out := map[int64]metadata.Entry{}
	for _, id := range ids {
		if _, ok := d.names[id]; ok {
			out[id] = metadata.Entry{Kind: metadata.Manga}
		}
	}
	return out, nil
}

func (d fakeDump) Candidates(_ context.Context, ids []int64) (map[int64]metadata.Candidate, error) {
	out := map[int64]metadata.Candidate{}
	for _, id := range ids {
		out[id] = metadata.Candidate{Provider: "test", ProviderID: strconv.FormatInt(id, 10), PrimaryTitle: d.names[id][0]}
	}
	return out, nil
}

func (fakeDump) Close() error { return nil }

func TestAKeptDatabaseMatchesUnmatchedTitlesByAnyOfTheirNames(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`INSERT INTO media (id, external_id, content_type, title, added_at) VALUES
		(1, 'a', 'manga', 'Jeoldaehoegwi', CURRENT_TIMESTAMP),
		(2, 'b', 'manga', 'Nothing Like It', CURRENT_TIMESTAMP),
		(3, 'c', 'manga', 'Regression', CURRENT_TIMESTAMP);
		INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (3, 'test', '99', 0.9, 0)`); err != nil {
		t.Fatal(err)
	}
	d := fakeDump{names: map[int64][]string{10: {"Absolute Regression", "Jeoldaehoegwi"}, 11: {"Regression"}}}
	dir := t.TempDir()
	if err := buildIndex(context.Background(), d, dir); err != nil {
		t.Fatal(err)
	}
	ix, err := db.OpenRaw(filepath.Join(dir, indexFile))
	if err != nil {
		t.Fatal(err)
	}
	k := &kept{dump: d, index: ix}
	t.Cleanup(k.Close)
	src := metadata.Source{Key: "test", Covers: []metadata.ContentType{metadata.Manga}}
	res, err := k.match(context.Background(), conn, src, []int64{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.matched, []int64{1}) {
		t.Errorf("matched %v, want only title 1", res.matched)
	}
	for id, want := range map[int64]string{1: "10", 2: "", 3: "99"} {
		if got := linkOf(t, conn, id); got != want {
			t.Errorf("title %d matched %q, want %q", id, got, want)
		}
	}
}

// keptDownload opens a dump already on disk and never downloads.
type keptDownload struct {
	hangingDownload
	dump fakeDump
}

func (k keptDownload) Open(context.Context, string) (metadata.Dump, error) { return k.dump, nil }

type countRecomputes struct{ n *int }

func (c countRecomputes) RecomputeAll(context.Context) error {
	*c.n++
	return nil
}

func TestAStaleIndexIsRebuiltAndMatchesTitlesSpacedDifferently(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`INSERT INTO media (id, external_id, content_type, title, added_at) VALUES
		(1, 'a', 'manga', 'Kumo Desu ga, Nani ka?', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	d := fakeDump{names: map[int64][]string{10: {"Kumo desuga, Nanika?"}}}
	on := func() (bool, error) { return true, nil }
	var recomputes int
	src := metadata.Source{Key: "test", Covers: []metadata.ContentType{metadata.Manga}, Download: keptDownload{dump: d}}
	im := New(conn, t.TempDir(), src, Settings{Enabled: on, Keep: on, AllowMetered: func() bool { return true }}, countRecomputes{&recomputes})
	if err := os.MkdirAll(im.keptDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := buildIndex(context.Background(), d, im.keptDir()); err != nil {
		t.Fatal(err)
	}
	ix, err := db.OpenRaw(filepath.Join(im.keptDir(), indexFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	ix.Close()

	im.settleKept(context.Background())
	t.Cleanup(im.closeKept)
	if !im.holding() {
		t.Fatal("a stale index was dropped instead of rebuilt")
	}
	if got := linkOf(t, conn, 1); got != "10" {
		t.Errorf("title matched %q, want 10", got)
	}
	if recomputes != 1 {
		t.Errorf("recomputed %d times, want 1", recomputes)
	}
}

func TestSwitchingKeepOffDeletesTheKeptDatabaseButAFailedReadDoesNot(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	var keep, unreadable atomic.Bool
	unreadable.Store(true)
	im := New(conn, t.TempDir(), metadata.Source{Key: "test", Download: hangingDownload{asked: make(chan struct{})}}, Settings{
		Enabled: func() (bool, error) { return true, nil }, AllowMetered: func() bool { return true },
		Keep: func() (bool, error) {
			if unreadable.Load() {
				return false, context.Canceled
			}
			return keep.Load(), nil
		},
	}, nil)
	if err := os.MkdirAll(im.keptDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	im.settleKept(context.Background())
	if _, err := os.Stat(im.keptDir()); err != nil {
		t.Fatalf("kept database deleted when its setting couldn't be read: %v", err)
	}
	unreadable.Store(false)
	im.settleKept(context.Background())
	if _, err := os.Stat(im.keptDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("kept database still there with keep off: %v", err)
	}
	keep.Store(true)
	if due := im.due(im.Status(context.Background())); due.After(time.Now()) {
		t.Errorf("asked to keep a database it never downloaded: due %v, want now", due)
	}
}

func TestKeptDatabasesOfRetiredSourcesAreRemoved(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"offered.kept", "retired.kept"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	RemoveRetired(dir, map[string]*Importer{"offered": nil})
	if _, err := os.Stat(filepath.Join(dir, "offered.kept")); err != nil {
		t.Fatalf("an offered source's kept database was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "retired.kept")); !os.IsNotExist(err) {
		t.Fatal("a retired source's kept database was left behind")
	}
}

// halfwayDownload serves size bytes and stops unpacking halfway until let in.
type halfwayDownload struct {
	url        string
	size       int64
	sum        string
	half, gone chan struct{}
}

func (halfwayDownload) Every() time.Duration { return time.Hour }

func (h halfwayDownload) Latest(context.Context, *http.Client) (metadata.File, error) {
	return metadata.File{URL: h.url, SHA256: h.sum, Size: h.size}, nil
}

func (h halfwayDownload) Unpack(_ context.Context, r io.Reader, _ string) (metadata.Dump, error) {
	if _, err := io.CopyN(io.Discard, r, h.size/2); err != nil {
		return nil, err
	}
	close(h.half)
	<-h.gone
	return fakeDump{}, nil
}

func (halfwayDownload) Open(context.Context, string) (metadata.Dump, error) {
	return nil, errors.New("never reached")
}

func TestStatusShowsHowMuchOfTheDownloadHasArrived(t *testing.T) {
	body := make([]byte, 1<<20)
	sum := sha256.Sum256(body)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	t.Cleanup(srv.Close)
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	dl := halfwayDownload{url: srv.URL, size: int64(len(body)), sum: hex.EncodeToString(sum[:]), half: make(chan struct{}), gone: make(chan struct{})}
	im := New(conn, t.TempDir(), metadata.Source{Key: "test", Download: dl}, Settings{
		Enabled: func() (bool, error) { return true, nil }, AllowMetered: func() bool { return true }, Keep: func() (bool, error) { return false, nil },
	}, nil)
	ctx := context.Background()
	done := make(chan struct{})
	go func() { im.pass(ctx, true); close(done) }()
	<-dl.half
	if st := im.Status(ctx); st.Step != StepDownload || st.Progress < 0.5 || st.Progress >= 1 {
		t.Errorf("halfway through: step %q, progress %.2f", st.Step, st.Progress)
	}
	close(dl.gone)
	<-done
	if st := im.Status(ctx); st.Running || st.Step != "" {
		t.Errorf("after the import: running %v, step %q", st.Running, st.Step)
	}
}
