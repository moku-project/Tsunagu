package imports

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"tsunagu/backend/internal/backup"
	"tsunagu/backend/internal/backup/mihonpb"
	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
	gosync "tsunagu/backend/internal/sync"
	"tsunagu/backend/internal/titles"
	"tsunagu/backend/internal/tracker"
)

type fixture struct {
	t    *testing.T
	db   *sql.DB
	q    *sqlcgen.Queries
	svc  *Service
	dir  string
	fake *fakeSandbox
}

// fakeSandbox is a source that has the titles in results, each with two chapters.
type fakeSandbox struct {
	sandboxv1.UnimplementedExtensionServiceServer
	results  []*sandboxv1.EntrySummary
	searches int
}

func (s *fakeSandbox) Search(_ context.Context, r *sandboxv1.SearchRequest) (*sandboxv1.SearchResponse, error) {
	s.searches++
	return &sandboxv1.SearchResponse{Results: s.results}, nil
}

func (s *fakeSandbox) GetChapters(_ context.Context, r *sandboxv1.EntryRequest) (*sandboxv1.ChapterList, error) {
	return &sandboxv1.ChapterList{Chapters: []*sandboxv1.ChapterSummary{
		{SourceChapterId: r.SourceEntryId + "/1", Name: "Chapter 1", Number: 1},
		{SourceChapterId: r.SourceEntryId + "/2", Name: "Chapter 2", Number: 2},
	}}, nil
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	conn, err := tdb.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	q := sqlcgen.New(conn)
	sy := gosync.New(conn, q, filepath.Join(dir, "cache"), filepath.Join(dir, "media"))
	fake := &fakeSandbox{}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	sandboxv1.RegisterExtensionServiceServer(srv, fake)
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)
	c, err := sandbox.NewClient(lis.Addr().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	ensure := func(context.Context) (*sandbox.Client, error) { return c, nil }
	return &fixture{t: t, db: conn, q: q, svc: New(conn, q, sy, ensure, tracker.NewManager(q, nil)), dir: dir, fake: fake}
}

func (f *fixture) extension(pkg string, sourceID int64) sqlcgen.Extension {
	f.t.Helper()
	ctx := context.Background()
	repo, err := f.q.CreateRepository(ctx, sqlcgen.CreateRepositoryParams{
		IndexUrl: "https://example.com/" + pkg, Name: sql.NullString{String: pkg, Valid: true}, ContentType: "manga",
	})
	if err != nil {
		f.t.Fatal(err)
	}
	ext, err := f.q.UpsertExtension(ctx, sqlcgen.UpsertExtensionParams{
		RepositoryID: repo.ID, PackageName: pkg, Name: "Test Source", Version: "1.0.0",
		ContentType: "manga", Lang: "en", ApkUrl: "https://example.com/" + pkg + ".apk",
	})
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.q.UpdateExtensionLoadedMeta(ctx, sqlcgen.UpdateExtensionLoadedMetaParams{SupportsLatest: ext.SupportsLatest, BaseUrl: ext.BaseUrl, SourceID: sourceID, ID: ext.ID}); err != nil {
		f.t.Fatal(err)
	}
	installed, err := f.q.MarkExtensionInstalled(ctx, sqlcgen.MarkExtensionInstalledParams{ID: ext.ID})
	if err != nil {
		f.t.Fatal(err)
	}
	return installed
}

func (f *fixture) login(trackerKey string) {
	f.t.Helper()
	if _, err := f.q.UpsertTrackerAccount(context.Background(), sqlcgen.UpsertTrackerAccountParams{TrackerType: trackerKey, AccessToken: "token", Username: "me"}); err != nil {
		f.t.Fatal(err)
	}
}

// importBackup reads b as a .tachibk, reviews it, runs it and waits for it to finish.
func (f *fixture) importBackup(b *mihonpb.Backup) View {
	f.t.Helper()
	path := filepath.Join(f.dir, fmt.Sprintf("backup-%d.tachibk", time.Now().UnixNano()))
	if err := backup.WriteMihonFile(path, b); err != nil {
		f.t.Fatal(err)
	}
	job, err := f.svc.StartMihon(context.Background(), path, "backup")
	if err != nil {
		f.t.Fatal(err)
	}
	return f.run(job.ID)
}

func (f *fixture) run(id int64) View {
	f.t.Helper()
	return f.runWith(id, []string{})
}

func (f *fixture) runWith(id int64, sources []string) View {
	f.t.Helper()
	ctx := context.Background()
	if err := f.svc.Run(ctx, id, true, sources); err != nil {
		f.t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		v, err := f.svc.View(ctx, id)
		if err != nil {
			f.t.Fatal(err)
		}
		if v.Job.State != StateRunning {
			if v.Job.Error.Valid {
				f.t.Fatalf("import failed: %s", v.Job.Error.String)
			}
			return v
		}
	}
	f.t.Fatal("import didn't finish")
	return View{}
}

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newFixture(t)
	ext := src.extension("com.example.test", 123456789)
	media, source, err := titles.ForSource(ctx, src.q, titles.Listing{Extension: ext, ExternalID: "/manga/one-piece", Title: "One Piece", Status: "Ongoing", Author: "Oda", WithDetails: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.q.AddMediaToLibrary(ctx, media.ID); err != nil {
		t.Fatal(err)
	}
	folder, err := src.q.CreateFolder(ctx, sqlcgen.CreateFolderParams{Name: "Favorites"})
	if err != nil {
		t.Fatal(err)
	}
	if err := src.q.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{MediaID: media.ID, FolderID: folder.ID}); err != nil {
		t.Fatal(err)
	}
	ch, err := src.q.CreateChapter(ctx, sqlcgen.CreateChapterParams{MediaID: media.ID, SourceID: source.ID, ExternalID: "/manga/one-piece/1", Title: sql.NullString{String: "Romance Dawn", Valid: true}, Number: sql.NullFloat64{Float64: 1, Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.q.MarkChapterCompleted(ctx, sqlcgen.MarkChapterCompletedParams{MediaID: media.ID, ChapterID: ch.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.q.SetChapterBookmarked(ctx, sqlcgen.SetChapterBookmarkedParams{Bookmarked: true, ID: ch.ID, MediaID: media.ID}); err != nil {
		t.Fatal(err)
	}
	src.login(tracker.AniListKey)
	acct, _ := src.q.GetTrackerAccount(ctx, tracker.AniListKey)
	if _, err := src.q.UpsertTrackerLink(ctx, sqlcgen.UpsertTrackerLinkParams{MediaID: media.ID, TrackerAccountID: acct.ID, ExternalTrackerID: "999", TrackerTitle: "One Piece", Status: 1, LastChapterRead: 1, SyncProgress: true}); err != nil {
		t.Fatal(err)
	}
	b, err := backup.Export(ctx, src.q)
	if err != nil {
		t.Fatal(err)
	}

	dst := newFixture(t)
	dstExt := dst.extension("com.example.test", 123456789)
	dst.login(tracker.AniListKey)
	v := dst.importBackup(b)
	if v.Outcomes[OutcomeImported] != 1 || v.Done != 1 {
		t.Fatalf("outcomes = %v", v.Outcomes)
	}
	got, err := dst.q.GetMediaBySource(ctx, sqlcgen.GetMediaBySourceParams{PackageName: dstExt.PackageName, ExternalID: "/manga/one-piece"})
	if err != nil || got.Title != "One Piece" || !got.AddedAt.Valid {
		t.Fatalf("imported title = %+v, %v", got, err)
	}
	chapters, _ := dst.q.ListChaptersByMedia(ctx, got.ID)
	if len(chapters) != 1 || !chapters[0].Bookmarked {
		t.Fatalf("chapters = %+v", chapters)
	}
	if n := dst.count(`SELECT COUNT(*) FROM reading_progress WHERE media_id = ? AND completed = 1`, got.ID); n != 1 {
		t.Fatalf("read chapters = %d, want 1", n)
	}
	folders, _ := dst.q.ListFoldersByMediaIDs(ctx, []int64{got.ID})
	if len(folders) != 1 || folders[0].Name != "Favorites" {
		t.Fatalf("folders = %+v", folders)
	}
	if n := dst.count(`SELECT COUNT(*) FROM tracker_links WHERE media_id = ? AND external_tracker_id = '999'`, got.ID); n != 1 {
		t.Fatalf("tracker links = %d, want 1", n)
	}
}

// Nothing is skipped silently: each title says what it needs before the import runs.
func TestReviewSaysWhatEachTitleNeeds(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.extension("com.example.installed", 1)
	// A repo lists source 2, but its extension isn't installed.
	repo, err := f.q.CreateRepository(ctx, sqlcgen.CreateRepositoryParams{IndexUrl: "https://repo.example/index.json", ContentType: "manga"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.q.UpsertExtension(ctx, sqlcgen.UpsertExtensionParams{RepositoryID: repo.ID, PackageName: "com.example.missing", Name: "Missing Scans", Version: "1", ContentType: "manga", Lang: "en", ApkUrl: "x.apk"}); err != nil {
		t.Fatal(err)
	}
	if err := f.q.AddRepositorySource(ctx, sqlcgen.AddRepositorySourceParams{SourceID: 2, RepositoryID: repo.ID, PackageName: "com.example.missing", Name: "Missing Scans", Lang: "en"}); err != nil {
		t.Fatal(err)
	}

	b := &mihonpb.Backup{
		Manga: []*mihonpb.BackupManga{
			{Source: 1, Url: "/a", Title: "Installed"},
			{Source: 2, Url: "/b", Title: "Needs An Extension"},
			{Source: 3, Url: "/c", Title: "Unknown Source", Tracking: []*mihonpb.BackupTracking{{SyncId: 2, MediaId: 77, Title: "Unknown Source", LastChapterRead: 4}}},
			{Source: 4, Url: "/d", Title: "Gone"},
		},
		ExtensionStores: []*mihonpb.BackupExtensionStore{{IndexUrl: "https://other.example/index.json", Name: "Other"}},
	}
	path := filepath.Join(f.dir, "b.tachibk")
	if err := backup.WriteMihonFile(path, b); err != nil {
		t.Fatal(err)
	}
	job, err := f.svc.StartMihon(ctx, path, "b")
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.svc.View(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Plans[PlanReady] != 1 || v.Plans[PlanExtension] != 1 || v.Plans[PlanSearch] != 2 {
		t.Fatalf("plans = %v", v.Plans)
	}
	if len(v.MissingExtensions) != 1 || v.MissingExtensions[0].Name != "Missing Scans" || v.MissingExtensions[0].Count != 1 {
		t.Fatalf("missing extensions = %+v", v.MissingExtensions)
	}
	if len(v.MissingRepos) != 1 || v.MissingRepos[0] != "https://other.example/index.json" {
		t.Fatalf("missing repos = %v", v.MissingRepos)
	}
	if len(v.MissingTrackers) != 1 || v.MissingTrackers[0].Key != tracker.AniListKey {
		t.Fatalf("missing trackers = %+v", v.MissingTrackers)
	}

	f.login(tracker.AniListKey)
	v = f.run(job.ID)
	// No source to search: the tracked title is kept with its tracking, the other is skipped with a reason.
	if v.Outcomes[OutcomeImported] != 1 || v.Outcomes[OutcomeTrackerOnly] != 1 || v.Outcomes[OutcomeSkipped] != 2 {
		t.Fatalf("outcomes = %v", v.Outcomes)
	}
	skipped, _ := f.svc.Items(ctx, job.ID, "", OutcomeSkipped)
	for _, it := range skipped {
		if it.Note == "" {
			t.Errorf("%q skipped without saying why", it.Title)
		}
	}
	if n := f.count(`SELECT COUNT(*) FROM media WHERE external_id = 'anilist:77' AND added_at IS NOT NULL`); n != 1 {
		t.Fatalf("tracker-only titles = %d, want 1", n)
	}
}

// A tracker's list lands on titles the library has, by tracker link or exact name, without duplicates.
func TestTrackerListMergesIntoTheLibrary(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	ext := f.extension("com.example.test", 1)
	f.login(tracker.AniListKey)
	add := func(id, title string) sqlcgen.Medium {
		m, _, err := f.svc.titles.ForSource(ctx, titles.Listing{Extension: ext, ExternalID: id, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.q.AddMediaToLibrary(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		return m
	}
	byName := add("/frieren", "Sousou no Frieren")
	add("/blue", "Blue Lock")
	add("/blue2", "Blue Lock")

	entries := fromTracker(tracker.AniListKey, "manga", []tracker.LibraryEntry{
		{RemoteID: "1", TitleEnglish: "Frieren: Beyond Journey's End", TitleRomaji: "Sousou no Frieren", Progress: 3, Status: tracker.StatusReading},
		{RemoteID: "2", Title: "Blue Lock", Progress: 1},
		{RemoteID: "3", Title: "Nowhere To Be Found", Progress: 9},
	})
	job, err := f.svc.create(ctx, KindTracker, "AniList", tracker.AniListKey, "manga", nil, nil, entries)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := f.svc.Items(ctx, job.ID, "", "")
	if items[0].Plan != PlanLibrary || items[0].MediaID.Int64 != byName.ID {
		t.Fatalf("Frieren plan = %s on %d, want the library title %d", items[0].Plan, items[0].MediaID.Int64, byName.ID)
	}
	// Two library titles share the name, so neither is guessed at.
	if items[1].Plan != PlanSearch {
		t.Fatalf("Blue Lock plan = %s, want search", items[1].Plan)
	}

	v := f.run(job.ID)
	if v.Outcomes[OutcomeMerged] != 1 || v.Outcomes[OutcomeTrackerOnly] != 2 {
		t.Fatalf("outcomes = %v", v.Outcomes)
	}
	if n := f.count(`SELECT COUNT(*) FROM tracker_links WHERE media_id = ? AND external_tracker_id = '1'`, byName.ID); n != 1 {
		t.Fatal("Frieren wasn't linked to its tracker entry")
	}

	// Importing the list again changes nothing: every entry is tracked now.
	again, err := f.svc.create(ctx, KindTracker, "AniList", tracker.AniListKey, "manga", nil, nil, entries)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := f.svc.View(ctx, again.ID); v.Plans[PlanLibrary] != 3 {
		t.Fatalf("second import plans = %v, want all in the library", v.Plans)
	}
}

func TestImportIsIdempotentAndBatchesLargeBackups(t *testing.T) {
	f := newFixture(t)
	f.extension("com.example.test", 42)
	b := &mihonpb.Backup{Categories: []*mihonpb.BackupCategory{{Name: "Reading"}}}
	const n = 60
	for i := 0; i < n; i++ {
		b.Manga = append(b.Manga, &mihonpb.BackupManga{
			Source: 42, Url: fmt.Sprintf("/manga/%d", i), Title: fmt.Sprintf("Title %d", i), Categories: []int64{0},
			Chapters: []*mihonpb.BackupChapter{
				{Url: fmt.Sprintf("/c/%d/1", i), Name: "One", ChapterNumber: 1, Read: true},
				{Url: fmt.Sprintf("/c/%d/2", i), Name: "Two", ChapterNumber: 2},
			},
		})
	}
	if v := f.importBackup(b); v.Outcomes[OutcomeImported] != n {
		t.Fatalf("outcomes = %v", v.Outcomes)
	}
	if c, r := f.count(`SELECT COUNT(*) FROM chapters`), f.count(`SELECT COUNT(*) FROM reading_progress WHERE completed = 1`); c != 2*n || r != n {
		t.Fatalf("chapters = %d, read = %d", c, r)
	}
	v := f.importBackup(b)
	if v.Outcomes[OutcomeImported]+v.Outcomes[OutcomeMerged] != n || f.count(`SELECT COUNT(*) FROM media`) != n || f.count(`SELECT COUNT(*) FROM folders WHERE name = 'Reading'`) != 1 {
		t.Fatalf("second import: %v, %d titles", v.Outcomes, f.count(`SELECT COUNT(*) FROM media`))
	}
}

// Two languages of one extension restore apart even under the same URL.
func TestImportRestoresEveryLanguageOfAnExtension(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	base := f.extension("com.example.multi", 42)
	if err := f.q.UpsertExtensionLanguage(ctx, sqlcgen.UpsertExtensionLanguageParams{PackageName: "com.example.multi#43", ContentType: "manga", Lang: "ja", SourceID: 43, ExtensionID: base.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.q.SetExtensionEnabled(ctx, sqlcgen.SetExtensionEnabledParams{Enabled: false, PackageName: "com.example.multi#43"}); err != nil {
		t.Fatal(err)
	}
	v := f.importBackup(&mihonpb.Backup{Manga: []*mihonpb.BackupManga{
		{Source: 42, Url: "/manga/1", Title: "One"},
		{Source: 43, Url: "/manga/1", Title: "One (ja)"},
	}})
	if v.Outcomes[OutcomeImported] != 2 {
		t.Fatalf("outcomes = %v", v.Outcomes)
	}
	if n := f.count(`SELECT COUNT(DISTINCT media_id) FROM media_sources WHERE package_name LIKE 'com.example.multi%'`); n != 2 {
		t.Errorf("restored into %d titles, want 2", n)
	}
	if ja, err := f.q.GetExtensionByPackageName(ctx, "com.example.multi#43"); err != nil || !ja.Enabled {
		t.Errorf("the Japanese source after the import: enabled=%v %v, want on", ja.Enabled, err)
	}
}

func TestARestoredBackupExportsTheSameReadingState(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.extension("com.example.state", 7)
	scanB := "B"
	in := &mihonpb.Backup{
		Categories: []*mihonpb.BackupCategory{{Name: "Later", Order: 5}, {Name: "Empty", Order: 1}, {Name: "Reading", Order: 3}},
		Manga: []*mihonpb.BackupManga{{
			Source: 7, Url: "/m", Title: "M", Favorite: true, Categories: []int64{5},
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
	f.importBackup(in)
	out, err := backup.Export(ctx, f.q)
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
	want := map[string]*mihonpb.BackupChapter{}
	for _, c := range in.Manga[0].Chapters {
		want[c.Url] = c
	}
	m := out.Manga[0]
	for _, c := range m.Chapters {
		if w := want[c.Url]; c.Read != w.Read || c.LastPageRead != w.LastPageRead {
			t.Errorf("%s: read=%v page=%d, want read=%v page=%d", c.Url, c.Read, c.LastPageRead, w.Read, w.LastPageRead)
		}
	}
	history := map[string]*mihonpb.BackupHistory{}
	for _, h := range m.History {
		history[h.Url] = h
	}
	for _, w := range in.Manga[0].History {
		if h := history[w.Url]; h == nil || h.LastRead != w.LastRead || h.ReadDuration != w.ReadDuration {
			t.Errorf("history for %s = %+v, want %+v", w.Url, h, w)
		}
	}
	f.importBackup(out)
	if again, _ := backup.Export(ctx, f.q); len(again.Manga[0].History) != len(m.History) {
		t.Fatalf("re-importing doubled the history: %d entries, want %d", len(again.Manga[0].History), len(m.History))
	}
}

// A title with no usable source is searched for; only a close match is taken.
func TestUnmatchedTitlesAreSearchedFor(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.extension("com.example.test", 1)
	f.login(tracker.AniListKey)
	f.fake.results = []*sandboxv1.EntrySummary{
		{SourceEntryId: "/other", Title: "Frieren Side Stories"},
		{SourceEntryId: "/frieren", Title: "Sousou no Frieren"},
	}
	entries := fromTracker(tracker.AniListKey, "manga", []tracker.LibraryEntry{
		{RemoteID: "1", TitleEnglish: "Frieren: Beyond Journey's End", TitleRomaji: "Sousou no Frieren", Progress: 1},
		{RemoteID: "2", TitleEnglish: "Completely Different", Progress: 3},
	})
	job, err := f.svc.create(ctx, KindTracker, "AniList", tracker.AniListKey, "manga", nil, nil, entries)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := f.svc.View(ctx, job.ID); len(v.SearchSources) != 1 || v.SearchSources[0].PackageName != "com.example.test" {
		t.Fatalf("suggested sources = %+v", v.SearchSources)
	}
	v := f.runWith(job.ID, nil)
	if v.Outcomes[OutcomeImported] != 1 || v.Outcomes[OutcomeTrackerOnly] != 1 {
		t.Fatalf("outcomes = %v", v.Outcomes)
	}
	items, _ := f.svc.Items(ctx, job.ID, "", OutcomeImported)
	m, err := f.q.GetMedia(ctx, items[0].MediaID.Int64)
	if err != nil || m.Title != "Sousou no Frieren" {
		t.Fatalf("matched %+v, %v", m, err)
	}
	if !strings.Contains(items[0].Note, "Test Source") {
		t.Errorf("note %q doesn't say where it was found", items[0].Note)
	}
	// Its chapters came from the source and the tracker's progress marked chapter 1 read.
	if c, r := f.count(`SELECT COUNT(*) FROM chapters WHERE media_id = ?`, m.ID), f.count(`SELECT COUNT(*) FROM reading_progress WHERE media_id = ? AND completed = 1`, m.ID); c != 2 || r != 1 {
		t.Fatalf("chapters = %d, read = %d; want 2, 1", c, r)
	}
}
