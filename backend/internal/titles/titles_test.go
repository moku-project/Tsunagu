package titles_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titles"
)

type fixture struct {
	t     *testing.T
	ctx   context.Context
	db    *sql.DB
	q     *sqlcgen.Queries
	store *titles.Store
	exts  map[string]sqlcgen.Extension
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	f := &fixture{t: t, ctx: context.Background(), db: conn, q: sqlcgen.New(conn), store: titles.New(conn), exts: map[string]sqlcgen.Extension{}}
	// The order the server records for its metadata sources at startup.
	if err := titles.SetProviderOrder(f.ctx, f.q, []string{"anilist", "mangabaka"}); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO repositories (id, index_url) VALUES (1, 'https://r/index.min.json')`)
	for i, pkg := range []string{"src.a", "src.b", "src.c"} {
		f.exec(`INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed)
			VALUES (?, 1, ?, ?, '1', 'manga', 'en', 'x.apk', 1)`, i+1, pkg, "Source "+pkg[4:])
		ext, err := f.q.GetExtensionByPackageName(f.ctx, pkg)
		if err != nil {
			t.Fatal(err)
		}
		f.exts[pkg] = ext
	}
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.ExecContext(f.ctx, q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) int(q string, args ...any) int64 {
	f.t.Helper()
	var v int64
	if err := f.db.QueryRowContext(f.ctx, q, args...).Scan(&v); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return v
}

func (f *fixture) listing(pkg, id, title string) titles.Listing {
	return titles.Listing{Extension: f.exts[pkg], ExternalID: id, Title: title, Description: title + " description", WithDetails: true}
}

// title creates a title from a source and gives that source chapters numbered nums.
func (f *fixture) title(pkg, id, name string, nums ...float64) (sqlcgen.Medium, sqlcgen.MediaSource) {
	f.t.Helper()
	m, src, err := f.store.ForSource(f.ctx, f.listing(pkg, id, name))
	if err != nil {
		f.t.Fatal(err)
	}
	f.chapters(src, nums...)
	return m, src
}

func (f *fixture) chapters(src sqlcgen.MediaSource, nums ...float64) {
	f.t.Helper()
	for i, n := range nums {
		if _, err := f.q.CreateChapter(f.ctx, sqlcgen.CreateChapterParams{
			MediaID: src.MediaID, SourceID: src.ID, ExternalID: src.PackageName + "/" + src.ExternalID + "/" + fmtNum(n),
			Number: sql.NullFloat64{Float64: n, Valid: true}, SourceOrder: sql.NullInt64{Int64: int64(i), Valid: true},
		}); err != nil {
			f.t.Fatal(err)
		}
	}
}

func fmtNum(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

// visible maps each chapter number of the title's chapter list to the package serving it.
func (f *fixture) visible(mediaID int64) map[float64]string {
	f.t.Helper()
	rows, err := f.db.QueryContext(f.ctx, `SELECT c.number, s.package_name FROM chapters c JOIN media_sources s ON s.id = c.source_id
		WHERE c.media_id = ? AND c.source_id IN (SELECT source_id FROM active_sources)`, mediaID)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	out := map[float64]string{}
	for rows.Next() {
		var n float64
		var pkg string
		if err := rows.Scan(&n, &pkg); err != nil {
			f.t.Fatal(err)
		}
		if prev, dup := out[n]; dup {
			f.t.Fatalf("chapter %v listed twice (%s and %s)", n, prev, pkg)
		}
		out[n] = pkg
	}
	return out
}

func (f *fixture) chapterID(pkg, entry string, n float64) int64 {
	return f.int(`SELECT c.id FROM chapters c JOIN media_sources s ON s.id = c.source_id
		WHERE s.package_name = ? AND s.external_id = ? AND c.number = ?`, pkg, entry, n)
}

func TestForSourceFindsTheTitleThroughAnyOfItsSources(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "Title A")
	if m.SyncKey.String != titles.Key("src.a", "/a") {
		t.Fatalf("sync key %q", m.SyncKey.String)
	}
	if _, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "Title on B"), false); err != nil {
		t.Fatal(err)
	}
	l := f.listing("src.b", "/b", "Renamed on B")
	l.CoverURL = "https://b.example/cover.jpg"
	got, src, err := f.store.ForSource(f.ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != m.ID {
		t.Fatalf("the other source's entry opened title %d, want %d", got.ID, m.ID)
	}
	if got.Title != "Title A" {
		t.Fatalf("a non-active source's listing renamed the title to %q", got.Title)
	}
	// Each source keeps what it says about the entry, for comparing a title's sources.
	if src.Title != "Renamed on B" || src.CoverUrl.String != "https://b.example/cover.jpg" || src.Description.String != "Renamed on B description" {
		t.Fatalf("source listing %+v", src)
	}
	if n := f.int(`SELECT COUNT(*) FROM media`); n != 1 {
		t.Fatalf("%d titles, want 1", n)
	}
}

func TestTheChapterListIsTheActiveSources(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "T", 1, 2, 3)
	b, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "T"), false)
	if err != nil {
		t.Fatal(err)
	}
	f.chapters(b, 2, 3, 4)
	// Sources number chapters their own way, so nothing is filled in from another source.
	want := map[float64]string{1: "src.a", 2: "src.a", 3: "src.a"}
	if got := f.visible(m.ID); !equal(got, want) {
		t.Fatalf("chapter list %v, want %v", got, want)
	}
	// Not even a downloaded copy on another source.
	f.exec(`INSERT INTO downloads (chapter_id, status) VALUES (?, 'done')`, f.chapterID("src.b", "/b", 4))
	if got := f.visible(m.ID); !equal(got, want) {
		t.Fatalf("chapter list after a download on the other source %v", got)
	}
}

func TestSwitchingSourcesKeepsTheTitle(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "T", 1, 2)
	b, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "T"), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetActive(f.ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	f.chapters(b, 1, 2, 3)
	got, err := f.q.GetMedia(f.ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExternalID != "/b" || got.ExtensionID.Int64 != f.exts["src.b"].ID {
		t.Fatalf("title's active source is %d %s, want src.b /b", got.ExtensionID.Int64, got.ExternalID)
	}
	if v := f.visible(m.ID); !equal(v, map[float64]string{1: "src.b", 2: "src.b", 3: "src.b"}) {
		t.Fatalf("after switching, chapters come from %v", v)
	}
	if got.SyncKey.String != titles.Key("src.a", "/a") {
		t.Fatalf("switching changed the sync key to %q", got.SyncKey.String)
	}
	// And back.
	a, err := f.q.GetMediaSourceByIdentity(f.ctx, sqlcgen.GetMediaSourceByIdentityParams{PackageName: "src.a", ExternalID: "/a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetActive(f.ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if v := f.visible(m.ID); !equal(v, map[float64]string{1: "src.a", 2: "src.a"}) {
		t.Fatalf("after switching back, chapters come from %v", v)
	}
	if err := f.store.Reorder(f.ctx, m.ID, []int64{a.ID}); !errors.Is(err, titles.ErrWrongSources) {
		t.Fatalf("reorder missing a source: %v", err)
	}
}

func TestMergingTitlesCombinesThem(t *testing.T) {
	f := newFixture(t)
	into, _ := f.title("src.a", "/a", "Kept", 1, 2, 3)
	from, _ := f.title("src.b", "/b", "Merged", 2, 3, 4)
	f.exec(`UPDATE media SET added_at = '2026-01-01 00:00:00' WHERE id = ?`, from.ID)
	merged3 := f.chapterID("src.b", "/b", 3)
	f.exec(`INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (?, ?, 1, 1)`, from.ID, merged3)
	f.exec(`INSERT INTO folders (id, name, kind) VALUES (50, 'Reading', 'custom')`)
	f.exec(`INSERT INTO media_folders (media_id, folder_id) VALUES (?, 50)`, from.ID)
	f.exec(`DELETE FROM sync_dirty`)

	if err := f.store.Merge(f.ctx, into.ID, from.ID, false); err != nil {
		t.Fatal(err)
	}
	if n := f.int(`SELECT COUNT(*) FROM media WHERE id = ?`, from.ID); n != 0 {
		t.Fatal("merged title still there")
	}
	if n := f.int(`SELECT COUNT(*) FROM media_sources WHERE media_id = ?`, into.ID); n != 2 {
		t.Fatalf("%d sources after merging, want 2", n)
	}
	if got := f.visible(into.ID); !equal(got, map[float64]string{1: "src.a", 2: "src.a", 3: "src.a"}) {
		t.Fatalf("merged chapter list %v, want the kept title's own", got)
	}
	// The merged title's reading state stays on its own chapters, now part of the kept title; nothing
	// is matched across sources by number.
	if n := f.int(`SELECT COUNT(*) FROM reading_progress WHERE chapter_id = ? AND media_id = ?`, merged3, into.ID); n != 1 {
		t.Fatal("the merged title's progress didn't move with its chapter")
	}
	if n := f.int(`SELECT COUNT(*) FROM reading_progress WHERE chapter_id = ?`, f.chapterID("src.a", "/a", 3)); n != 0 {
		t.Fatal("merging copied reading state onto another source's chapter")
	}
	if n := f.int(`SELECT COUNT(*) FROM media_folders WHERE media_id = ? AND folder_id = 50`, into.ID); n != 1 {
		t.Fatal("folder didn't carry over")
	}
	if a := f.int(`SELECT COUNT(*) FROM media WHERE id = ? AND added_at = '2026-01-01 00:00:00'`, into.ID); a != 1 {
		t.Fatal("library date isn't the earlier of the two")
	}
	if id := f.int(`SELECT media_id FROM media_sync_aliases WHERE key = ?`, titles.Key("src.b", "/b")); id != into.ID {
		t.Fatalf("merged title's key leads to %d", id)
	}
	if n := f.int(`SELECT COUNT(*) FROM sync_dirty WHERE kind = 'library' AND op = 'remove'`); n != 0 {
		t.Fatal("merging told other devices the title was removed")
	}
	if n := f.int(`SELECT COUNT(*) FROM sync_dirty WHERE kind = 'title_source' AND field = ?`, titles.Key("src.b", "/b")); n != 1 {
		t.Fatal("merging didn't share the moved source")
	}
}

func TestAttachingAnotherTitlesSourceMergesIt(t *testing.T) {
	f := newFixture(t)
	into, _ := f.title("src.a", "/a", "A", 1)
	other, _ := f.title("src.b", "/b", "B", 1, 2)
	if _, err := f.store.Attach(f.ctx, into.ID, f.listing("src.b", "/b", "B"), false); err != nil {
		t.Fatal(err)
	}
	if n := f.int(`SELECT COUNT(*) FROM media WHERE id = ?`, other.ID); n != 0 {
		t.Fatal("the entry's own title wasn't merged in")
	}
	if n := f.int(`SELECT COUNT(*) FROM chapters WHERE media_id = ?`, into.ID); n != 3 {
		t.Fatalf("%d chapters on the title, want both sources' 3", n)
	}
}

func TestRemovingASourceTakesItsChapters(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "T", 1, 2)
	b, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "T"), false)
	if err != nil {
		t.Fatal(err)
	}
	f.chapters(b, 1, 2, 3)
	f.exec(`INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (?, ?, 1, 1)`, m.ID, f.chapterID("src.a", "/a", 2))
	f.exec(`INSERT INTO reading_progress (media_id, chapter_id, progress, completed) VALUES (?, ?, 1, 1)`, m.ID, f.chapterID("src.b", "/b", 2))
	f.exec(`INSERT INTO downloads (chapter_id, status) VALUES (?, 'done')`, f.chapterID("src.b", "/b", 3))
	var deleted []int64
	if _, err := f.store.Remove(f.ctx, b.ID, func(_ context.Context, ids []int64) error {
		deleted = ids
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 1 {
		t.Fatalf("downloads handed over: %v", deleted)
	}
	if n := f.int(`SELECT COUNT(*) FROM chapters WHERE source_id = ?`, b.ID); n != 0 {
		t.Fatal("the removed source's chapters are still there")
	}
	if n := f.int(`SELECT COUNT(*) FROM reading_progress WHERE chapter_id = ? AND completed`, f.chapterID("src.a", "/a", 2)); n != 1 {
		t.Fatal("removing a source touched progress on the source that stays")
	}
	a, _ := f.q.GetMediaSourceByIdentity(f.ctx, sqlcgen.GetMediaSourceByIdentityParams{PackageName: "src.a", ExternalID: "/a"})
	if _, err := f.store.Remove(f.ctx, a.ID, nil); !errors.Is(err, titles.ErrLastSource) {
		t.Fatalf("removing the last source: %v", err)
	}
}

func TestSplittingASourceMakesItsOwnTitle(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "T", 1)
	b, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "Other work"), false)
	if err != nil {
		t.Fatal(err)
	}
	f.chapters(b, 1, 2)
	f.exec(`UPDATE media SET added_at = CURRENT_TIMESTAMP WHERE id = ?`, m.ID)
	split, err := f.store.Split(f.ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if split.Title != "Other work" || !split.AddedAt.Valid {
		t.Fatalf("split title %+v", split)
	}
	if got := f.visible(split.ID); !equal(got, map[float64]string{1: "src.b", 2: "src.b"}) {
		t.Fatalf("split title's chapters %v", got)
	}
	if got := f.visible(m.ID); !equal(got, map[float64]string{1: "src.a"}) {
		t.Fatalf("original's chapters %v", got)
	}
	if split.SyncKey.String != titles.Key("src.b", "/b") {
		t.Fatalf("split title's key %q", split.SyncKey.String)
	}
}

func TestReadingFallsBackToAnotherSource(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "T", 1)
	b, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "T"), false)
	if err != nil {
		t.Fatal(err)
	}
	f.chapters(b, 1)
	own := f.chapterID("src.a", "/a", 1)
	sv := titles.NewServing(f.q)
	tried := []string{}
	pages, used, err := titles.Try(f.ctx, sv, own, func(x titles.Fetch) (int, error) {
		tried = append(tried, x.ExtensionPackageName)
		if x.ExtensionPackageName == "src.a" {
			return 0, errors.New("source down")
		}
		return 12, nil
	})
	if err != nil || pages != 12 {
		t.Fatalf("fallback: %d pages, %v", pages, err)
	}
	if used.ChapterID != own || used.ExtensionPackageName != "src.b" || used.SourceEntryID != "/b" {
		t.Fatalf("served as %+v", used)
	}
	if len(tried) != 2 || tried[0] != "src.a" {
		t.Fatalf("tried %v", tried)
	}
	// The next fetch of the chapter goes straight to the source that worked.
	c, err := sv.Candidates(f.ctx, own)
	if err != nil || c[0].ExtensionPackageName != "src.b" {
		t.Fatalf("candidates after fallback: %+v %v", c, err)
	}
}

func equal(a, b map[float64]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestATitleHasOneActiveSource(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "T")
	if _, err := f.db.ExecContext(f.ctx, `INSERT INTO media_sources (media_id, package_name, external_id, priority) VALUES (?, 'src.b', '/b', 0)`, m.ID); err == nil {
		t.Fatal("a second source at priority 0 was accepted")
	}
}

func TestForSourcesRecordsAPageInOneGo(t *testing.T) {
	f := newFixture(t)
	existing, _ := f.title("src.a", "/1", "One")
	found, err := f.store.ForSources(f.ctx, []titles.Listing{
		f.listing("src.a", "/1", "One"), f.listing("src.a", "/2", "Two"), f.listing("src.a", "/3", "Three"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 3 || found[0].Title.ID != existing.ID || found[1].Title.Title != "Two" || found[2].Source.ExternalID != "/3" {
		t.Fatalf("found %+v", found)
	}
	if n := f.int(`SELECT COUNT(*) FROM media`); n != 3 {
		t.Fatalf("%d titles, want 3", n)
	}
}

// The page server reads into the next chapter by number, on the same source.
func TestNextChapterIsTheNextNumberOnTheSameSource(t *testing.T) {
	f := newFixture(t)
	_, a := f.title("src.a", "/a", "T", 1, 2, 2.5, 3)
	m := a.MediaID
	b, err := f.store.Attach(f.ctx, m, f.listing("src.b", "/b", "T"), false)
	if err != nil {
		t.Fatal(err)
	}
	f.chapters(b, 2.1)
	next := func(n float64) (float64, error) {
		id, err := f.q.GetNextChapterID(f.ctx, f.chapterID("src.a", "/a", n))
		if err != nil {
			return 0, err
		}
		c, err := f.q.GetChapter(f.ctx, id)
		return c.Number.Float64, err
	}
	if n, err := next(2); err != nil || n != 2.5 {
		t.Errorf("after 2: %v %v, want 2.5 (not the other source's 2.1)", n, err)
	}
	if _, err := next(3); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("after the last chapter: %v", err)
	}
}

// A merged title's key stays an alias of the title it merged into; once its source leaves (split off or
// removed) the alias goes, so the key is free for a title of its own and that title syncs.
func TestASourceLeavingATitleFreesItsKey(t *testing.T) {
	f := newFixture(t)
	into, _ := f.title("src.a", "/a", "A", 1)
	from, _ := f.title("src.b", "/b", "B", 1)
	f.exec(`UPDATE media SET added_at = CURRENT_TIMESTAMP WHERE id IN (?, ?)`, into.ID, from.ID)
	if err := f.store.Merge(f.ctx, into.ID, from.ID, false); err != nil {
		t.Fatal(err)
	}
	b, _ := f.q.GetMediaSourceByIdentity(f.ctx, sqlcgen.GetMediaSourceByIdentityParams{PackageName: "src.b", ExternalID: "/b"})
	f.exec(`DELETE FROM sync_dirty`)
	split, err := f.store.Split(f.ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if split.SyncKey.String != titles.Key("src.b", "/b") {
		t.Fatalf("split title's key %q, want the source's own key", split.SyncKey.String)
	}
	if n := f.int(`SELECT COUNT(*) FROM media_sync_aliases WHERE key = ?`, titles.Key("src.b", "/b")); n != 0 {
		t.Fatal("the merged title's alias outlived the split")
	}
	// Other devices learn the source left the original title and arrived at the split one.
	if n := f.int(`SELECT COUNT(*) FROM sync_dirty WHERE kind = 'title_source' AND key = ? AND field = ? AND op = 'remove'`,
		titles.Key("src.a", "/a"), titles.Key("src.b", "/b")); n != 1 {
		t.Fatalf("%d removals recorded for the original title, want 1", n)
	}
	if n := f.int(`SELECT COUNT(*) FROM sync_dirty WHERE kind = 'title_source' AND key = ? AND op = 'add'`, split.SyncKey.String); n != 1 {
		t.Fatalf("%d arrivals recorded for the split title, want 1", n)
	}

	// Removing a merged source frees its key the same way.
	c, _ := f.title("src.c", "/c", "C", 1)
	if err := f.store.Merge(f.ctx, into.ID, c.ID, false); err != nil {
		t.Fatal(err)
	}
	cs, _ := f.q.GetMediaSourceByIdentity(f.ctx, sqlcgen.GetMediaSourceByIdentityParams{PackageName: "src.c", ExternalID: "/c"})
	if _, err := f.store.Remove(f.ctx, cs.ID, nil); err != nil {
		t.Fatal(err)
	}
	again, _, err := f.store.ForSource(f.ctx, f.listing("src.c", "/c", "C"))
	if err != nil || again.SyncKey.String != titles.Key("src.c", "/c") {
		t.Fatalf("re-added entry's key %q (%v), want its own", again.SyncKey.String, err)
	}
}

// Splitting off the source a title was first added from: that key stays with the original, and the split
// title takes it marked as split, the same key every device derives.
func TestSplittingTheFirstSourceUsesTheSplitKey(t *testing.T) {
	f := newFixture(t)
	m, a := f.title("src.a", "/a", "A", 1)
	if _, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "B"), false); err != nil {
		t.Fatal(err)
	}
	split, err := f.store.Split(f.ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := titles.Key("src.a", "/a") + titles.SplitSuffix; split.SyncKey.String != want {
		t.Fatalf("split title's key %q, want %q", split.SyncKey.String, want)
	}
	if orig, _ := f.q.GetMedia(f.ctx, m.ID); orig.SyncKey.String != titles.Key("src.a", "/a") {
		t.Fatalf("original title's key changed to %q", orig.SyncKey.String)
	}
}

func (f *fixture) genres(mediaID int64) []string {
	f.t.Helper()
	rows, err := f.q.ListGenresForMedia(f.ctx, mediaID)
	if err != nil {
		f.t.Fatal(err)
	}
	out := make([]string, len(rows))
	for i, g := range rows {
		out[i] = g.Name
	}
	return out
}

func TestASearchListingGivesATitleGenresOnlyWhenItHasNone(t *testing.T) {
	f := newFixture(t)
	searched := func(pkg, id string, genres ...string) titles.Found {
		f.t.Helper()
		found, err := f.store.ForSources(f.ctx, []titles.Listing{{Extension: f.exts[pkg], ExternalID: id, Title: id, Genres: genres}})
		if err != nil {
			f.t.Fatal(err)
		}
		return found[0]
	}

	first := searched("src.a", "/new", "Action", "Drama")
	if !first.GenresAdded || !slices.Equal(f.genres(first.Title.ID), []string{"Action", "Drama"}) {
		t.Fatalf("a new title's genres: added=%v %v", first.GenresAdded, f.genres(first.Title.ID))
	}
	again := searched("src.a", "/new", "Comedy")
	if again.GenresAdded || !slices.Equal(f.genres(first.Title.ID), []string{"Action", "Drama"}) {
		t.Fatalf("a later listing replaced the genres: added=%v %v", again.GenresAdded, f.genres(first.Title.ID))
	}

	m, _ := f.title("src.a", "/plain", "Plain")
	if got := searched("src.a", "/plain", "Romance"); !got.GenresAdded || !slices.Equal(f.genres(m.ID), []string{"Romance"}) {
		t.Fatalf("a title without genres: added=%v %v", got.GenresAdded, f.genres(m.ID))
	}

	if _, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/fallback", "Plain on B"), false); err != nil {
		t.Fatal(err)
	}
	f.exec(`DELETE FROM media_genres WHERE media_id = ?`, m.ID)
	if got := searched("src.b", "/fallback", "Horror"); got.GenresAdded || len(f.genres(m.ID)) != 0 {
		t.Fatalf("a fallback source's listing set the title's genres: added=%v %v", got.GenresAdded, f.genres(m.ID))
	}
}

func TestMergingSettlesAMatchAgainstAnUnlink(t *testing.T) {
	f := newFixture(t)
	into, _ := f.title("src.a", "/a", "Kept", 1)
	from, _ := f.title("src.b", "/b", "Merged", 1)
	// into was unlinked from AniList by hand; from has an automatic AniList match.
	f.exec(`INSERT INTO metadata_dismissed (media_id, provider) VALUES (?, 'anilist')`, into.ID)
	f.exec(`INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (?, 'anilist', '7', 0.9, 0)`, from.ID)
	f.exec(`INSERT INTO metadata_records (media_id, provider) VALUES (?, 'anilist')`, from.ID)
	// into has a MangaBaka match picked by hand; from was unlinked from MangaBaka.
	f.exec(`INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (?, 'mangabaka', '9', 1, 1)`, into.ID)
	f.exec(`INSERT INTO metadata_dismissed (media_id, provider) VALUES (?, 'mangabaka')`, from.ID)

	if err := f.store.Merge(f.ctx, into.ID, from.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := f.int(`SELECT COUNT(*) FROM metadata_links WHERE media_id = ? AND provider = 'anilist'`, into.ID); n != 0 {
		t.Error("an automatic match outweighed an unlink made by hand")
	}
	if n := f.int(`SELECT COUNT(*) FROM metadata_records WHERE media_id = ? AND provider = 'anilist'`, into.ID); n != 0 {
		t.Error("the dropped match's details stayed")
	}
	if n := f.int(`SELECT COUNT(*) FROM metadata_dismissed WHERE media_id = ? AND provider = 'anilist'`, into.ID); n != 1 {
		t.Error("the unlink was lost")
	}
	if n := f.int(`SELECT COUNT(*) FROM metadata_links WHERE media_id = ? AND provider = 'mangabaka' AND locked = 1`, into.ID); n != 1 {
		t.Error("an unlink outweighed a match picked by hand")
	}
	if n := f.int(`SELECT COUNT(*) FROM metadata_dismissed WHERE media_id = ? AND provider = 'mangabaka'`, into.ID); n != 0 {
		t.Error("a title kept both a match picked by hand and an unlink")
	}
}

func TestEveryStoredBatchIsAnnounced(t *testing.T) {
	f := newFixture(t)
	var heard [][]int64
	f.store.OnStored(func(ids []int64) { heard = append(heard, ids) })
	found, err := f.store.ForSources(f.ctx, []titles.Listing{f.listing("src.a", "1", "Frieren"), f.listing("src.a", "2", "Dandadan")})
	if err != nil {
		t.Fatal(err)
	}
	if len(heard) != 1 || len(heard[0]) != 2 || heard[0][0] != found[0].Title.ID || heard[0][1] != found[1].Title.ID {
		t.Errorf("heard %v, want the page's two titles once", heard)
	}
}
