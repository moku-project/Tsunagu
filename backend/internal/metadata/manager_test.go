package metadata

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titlematch"
)

func newTestManager(t *testing.T) (*Manager, context.Context) {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`INSERT INTO media (id, external_id, content_type, title, added_at) VALUES (1, 'a', 'manga', 'Tower Climber', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	m := NewManager(conn, sqlcgen.New(conn), []Source{
		{Key: AniList, Label: "AniList", Covers: []ContentType{Manga, Novel, Anime}, Lookup: &stubProvider{}},
		{Key: other, Label: "Other", Covers: []ContentType{Manga, Novel}, Lookup: &stubProvider{}, PartialSearch: true, Optional: true, OnByDefault: true},
	}, noRerank{})
	if err := m.RecordOrder(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, context.Background()
}

// other is a second source, which follows AniList matches and searches without details.
const other = "other"

type noRerank struct{}

func (noRerank) RecomputeMedia(context.Context, int64) error { return nil }

func (m *Manager) stub(key string) *stubProvider {
	src, _ := m.Source(key)
	return src.Lookup.(*stubProvider)
}

func TestAMangaBakaMatchDoesNotStopAniListMatching(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: other, ProviderID: "10", PrimaryTitle: "Tower Climber"}, 0.95, false); err != nil {
		t.Fatal(err)
	}
	if !m.mayAutoMatch(ctx, 1, AniList) {
		t.Fatal("a MangaBaka match kept AniList from matching the title")
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: AniList, ProviderID: "20"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if m.mayAutoMatch(ctx, 1, AniList) {
		t.Fatal("a title already matched on AniList would be matched again")
	}
}

func TestAniListFetchesTheEntryAnotherMatchTiesTheTitleTo(t *testing.T) {
	m, ctx := newTestManager(t)
	al := m.stub(AniList)
	al.found = []Candidate{{Provider: AniList, ProviderID: "77", PrimaryTitle: "Something Else Entirely"}}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: other, ProviderID: "10", PrimaryTitle: "Tower Climber", AniListID: "77"}, 0.95, false); err != nil {
		t.Fatal(err)
	}
	m.autoMatch(ctx, 1, m.sources[0], false)
	if l, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: 1, Provider: AniList}); err != nil || l.ProviderID != "77" || al.fetched != 1 {
		t.Fatalf("AniList link %+v (%v) after %d fetches, want entry 77 fetched once", l, err, al.fetched)
	}
}

func TestUnlinkingStaysUntilAMatchIsPickedByHand(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: AniList, ProviderID: "20", PrimaryTitle: "Tower Climber"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Unlink(ctx, 1, AniList); err != nil {
		t.Fatal(err)
	}
	if m.mayAutoMatch(ctx, 1, AniList) {
		t.Fatal("an unlinked title would be matched again automatically")
	}
	states, err := m.Providers(ctx, 1, Manga)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 || states[0].Link != nil || !states[0].Dismissed || states[1].Dismissed {
		t.Fatalf("states %+v, want AniList unlinked and dismissed, MangaBaka untouched", states)
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: AniList, ProviderID: "21", PrimaryTitle: "Tower Climber"}, 1, true); err != nil {
		t.Fatal(err)
	}
	states, _ = m.Providers(ctx, 1, Manga)
	if states[0].Dismissed || states[0].Link == nil || states[0].Link.Title != "Tower Climber" {
		t.Fatalf("after picking a match: %+v, want it linked, named and no longer dismissed", states[0])
	}
}

func TestAutomaticMatchesLeaveHandPicksAndUnlinksAlone(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: AniList, ProviderID: "21"}, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: AniList, ProviderID: "30"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if l, err := m.Link(ctx, 1); err != nil || l.ProviderID != "21" || l.Locked == 0 {
		t.Fatalf("link %+v (%v), want the match picked by hand", l, err)
	}
	if err := m.Unlink(ctx, 1, AniList); err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: AniList, ProviderID: "30"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if l, err := m.Link(ctx, 1); err != nil || l != nil {
		t.Fatalf("link %+v (%v), want the title to stay unlinked", l, err)
	}
}

func TestUnlinkingTakesBackTheCoverAMatchFilledIn(t *testing.T) {
	m, ctx := newTestManager(t)
	cover := func() string {
		var c sql.NullString
		if err := m.db.QueryRow(`SELECT cover_path FROM media WHERE id = 1`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c.String
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: other, ProviderID: "10", CoverURL: "https://mb/c.jpg"}, 0.95, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: AniList, ProviderID: "20", CoverURL: "https://al/c.jpg"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if c := cover(); c != "https://mb/c.jpg" {
		t.Fatalf("cover %q, want the first match's", c)
	}
	if err := m.Unlink(ctx, 1, other); err != nil {
		t.Fatal(err)
	}
	if c := cover(); c != "https://al/c.jpg" {
		t.Fatalf("cover %q after unlinking, want the remaining match's", c)
	}
	if err := m.Unlink(ctx, 1, AniList); err != nil {
		t.Fatal(err)
	}
	if c := cover(); c != "" {
		t.Fatalf("cover %q after unlinking every match, want none", c)
	}
}

type stubProvider struct {
	found   []Candidate
	fetched int

	mu       sync.Mutex
	searched []string
}

func (p *stubProvider) Key() string { return other }

func (p *stubProvider) Search(_ context.Context, query string, _ ContentType) ([]Candidate, error) {
	p.mu.Lock()
	p.searched = append(p.searched, query)
	p.mu.Unlock()
	return p.found, nil
}

func (p *stubProvider) heard(query string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.searched, query)
}

func (p *stubProvider) Fetch(_ context.Context, id string) (*Candidate, error) {
	p.fetched++
	for _, c := range p.found {
		if c.ProviderID == id {
			c.Tags = []Tag{{Name: "Tower", Weight: 100}}
			return &c, nil
		}
	}
	return nil, sql.ErrNoRows
}

func TestAddedTitlesAreMatchedOnEverySource(t *testing.T) {
	named := func(id, name, aniList string) Candidate {
		return Candidate{Provider: other, ProviderID: id, PrimaryTitle: name, Names: []titlematch.Name{{Text: name}}, AniListID: aniList}
	}
	m, ctx := newTestManager(t)
	stub := m.stub(other)
	stub.found = []Candidate{named("1", "Tower Climber", "99"), named("2", "Tap Tower", "20")}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: AniList, ProviderID: "20"}, 1, true); err != nil {
		t.Fatal(err)
	}

	if err := m.SetEnabled(ctx, other, false); err != nil {
		t.Fatal(err)
	}
	m.AutoEnrich(ctx, 1)
	if !m.mayAutoMatch(ctx, 1, other) {
		t.Fatal("a title was matched on a source that was switched off")
	}
	if err := m.AllowAutomatic(ctx, 1, other); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Search(ctx, other, "Tower", Manga); err == nil || stub.fetched != 0 {
		t.Fatal("a source that was switched off was still searched")
	}
	if _, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: 1, Provider: other}); err == nil {
		t.Fatal("allowing automatic matches searched a source that was switched off")
	}

	if err := m.SetEnabled(ctx, other, true); err != nil {
		t.Fatal(err)
	}
	m.AutoEnrich(ctx, 1)
	link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: 1, Provider: other})
	if err != nil {
		t.Fatal(err)
	}
	if link.ProviderID != "2" || link.Confidence != 1 {
		t.Fatalf("matched entry %s at %.2f, want the one tied to the AniList match", link.ProviderID, link.Confidence)
	}
	if tags, _ := m.q.ListTagsWithWeightForMedia(ctx, 1); len(tags) == 0 || stub.fetched != 1 {
		t.Fatalf("the match was not fetched whole: %d tags, %d fetches", len(tags), stub.fetched)
	}

	if err := m.Unlink(ctx, 1, AniList); err != nil {
		t.Fatal(err)
	}
	if err := m.Unlink(ctx, 1, other); err != nil {
		t.Fatal(err)
	}
	if err := m.AllowAutomatic(ctx, 1, other); err != nil {
		t.Fatal(err)
	}
	if link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: 1, Provider: other}); err != nil || link.ProviderID != "1" {
		t.Fatalf("without an AniList match the title should match by name, got %+v %v", link, err)
	}
}

func TestRemovingASourceDropsWhatItStored(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: other, ProviderID: "10", CoverURL: "https://other/c.jpg",
		Genres: []string{"Action"}, Names: []titlematch.Name{{Text: "Tower"}}}, 0.95, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`INSERT INTO media (id, external_id, content_type, title) VALUES (2, 'b', 'manga', 'Unlinked');
		INSERT INTO metadata_dismissed (media_id, provider) VALUES (2, 'other')`); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled(ctx, other, false); err != nil {
		t.Fatal(err)
	}

	m.sources = m.sources[:1]
	if err := m.RecordOrder(ctx); err != nil {
		t.Fatal(err)
	}
	pruned, err := m.Prune(ctx)
	if err != nil || !pruned {
		t.Fatalf("pruned %v (%v), want what the removed source stored dropped", pruned, err)
	}
	var left int
	if err := m.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM metadata_links) + (SELECT COUNT(*) FROM metadata_records) + (SELECT COUNT(*) FROM metadata_tags)
		+ (SELECT COUNT(*) FROM metadata_dismissed) + (SELECT COUNT(*) FROM media_titles WHERE origin = 'metadata')
		+ (SELECT COUNT(*) FROM media_genres) + (SELECT COUNT(*) FROM app_settings WHERE key LIKE 'source.other.%')
		+ (SELECT COUNT(*) FROM media WHERE cover_path IS NOT NULL)`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d rows of the removed source left behind", left)
	}
	if again, err := m.Prune(ctx); err != nil || again {
		t.Fatalf("a second prune found %v (%v), want nothing left to drop", again, err)
	}
}

func TestBackfillTakesTheLibraryThenBrowsedTitlesOfTheKindsAsked(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.db.Exec(`
		INSERT INTO repositories (id, index_url) VALUES (1, 'https://repo');
		INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed) VALUES (1, 1, 'p', 'P', '1', 'anime', 'en', 'x.apk', 1);
		UPDATE media SET extension_id = 1 WHERE id = 1;
		INSERT INTO media (id, external_id, content_type, title, extension_id, last_viewed_at) VALUES
			(2, 'b', 'anime', 'Browsed Long Ago', 1, '2020-01-01'),
			(3, 'c', 'anime', 'Browsed Lately', 1, CURRENT_TIMESTAMP),
			(4, 'd', 'manga', 'Browsed Comic', 1, CURRENT_TIMESTAMP),
			(5, 'e', 'anime', 'Missed Lately', 1, CURRENT_TIMESTAMP);
		INSERT INTO metadata_misses (media_id, provider, missed_at) VALUES (5, 'anilist', CURRENT_TIMESTAMP);
	`); err != nil {
		t.Fatal(err)
	}
	rows, err := m.q.ListMediaToBackfill(ctx, sqlcgen.ListMediaToBackfillParams{
		Covers: jsonList([]ContentType{Manga, Novel, Anime}), Browsed: jsonList([]ContentType{Anime}), Provider: AniList, Lim: 10})
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, r := range rows {
		got = append(got, r.ID)
	}
	if want := []int64{1, 3, 2}; !slices.Equal(got, want) {
		t.Fatalf("backfill order %v, want %v: the library, then browsed anime newest first, nothing missed lately", got, want)
	}
}

type heardLocal chan []int64

func (h heardLocal) MatchTitles(_ context.Context, ids []int64) []int64 {
	h <- ids
	return nil
}

func TestStoredTitlesAreMatchedLocallyInOneBatch(t *testing.T) {
	m, _ := newTestManager(t)
	heard := make(heardLocal, 4)
	m.UseLocal(other, heard)
	m.Stored([]int64{1, 2})
	m.Stored([]int64{2, 3})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.RunLocalMatching(ctx)
	got := <-heard
	slices.Sort(got)
	if !slices.Equal(got, []int64{1, 2, 3}) {
		t.Fatalf("matched %v, want the two batches as one: [1 2 3]", got)
	}
}

func TestQueuedLookupsSkipTitlesOutsideTheLibrary(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.db.Exec(`INSERT INTO media (id, external_id, content_type, title) VALUES (2, 'b', 'manga', 'Tap Tower')`); err != nil {
		t.Fatal(err)
	}
	stub := m.stub(AniList)
	m.Enrich(2)
	m.Enrich(1)
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { m.RunLookups(run); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !stub.heard("Tower Climber") {
		if time.Now().After(deadline) {
			t.Fatal("the library title was never looked up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if stub.heard("Tap Tower") {
		t.Fatal("a title outside the library was looked up")
	}
}

func TestFirstPicksTheEarliestSourceInOrder(t *testing.T) {
	m := &Manager{sources: []Source{{Key: AniList}, {Key: "mangabaka"}, {Key: "animedb"}}}
	links := []sqlcgen.MetadataLink{{Provider: "animedb"}, {Provider: "mangabaka"}}
	if got := m.First(links); got == nil || got.Provider != "mangabaka" {
		t.Fatalf("got %+v, want the MangaBaka link", got)
	}
	if got := m.First(nil); got != nil {
		t.Fatalf("got %+v for no links", got)
	}
}

func TestAMatchPickedOnAnotherDeviceIsFetchedHere(t *testing.T) {
	m, ctx := newTestManager(t)
	m.stub(AniList).found = []Candidate{{Provider: AniList, ProviderID: "5", PrimaryTitle: "Tower of God", Description: "A tower."}}
	if _, err := m.db.Exec(`INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (1, 'anilist', '5', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	m.MatchDecided(ctx, 1, AniList)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var desc sql.NullString
		err := m.db.QueryRow(`SELECT description FROM metadata_records WHERE media_id = 1 AND provider = 'anilist'`).Scan(&desc)
		if err == nil && desc.String == "A tower." {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the picked entry was never fetched: %v %q", err, desc.String)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if l, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: 1, Provider: AniList}); err != nil || l.Locked != 1 || l.ProviderID != "5" {
		t.Errorf("link after the fetch: %+v %v, want entry 5 still picked by hand", l, err)
	}
}
