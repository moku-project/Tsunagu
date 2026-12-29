package metadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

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
	return NewManager(conn, sqlcgen.New(conn), Settings{MangaBaka: func() bool { return true }}), context.Background()
}

func TestAMangaBakaMatchDoesNotStopAniListMatching(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: MangaBakaProvider, ProviderID: "10", PrimaryTitle: "Tower Climber"}, 0.95, false); err != nil {
		t.Fatal(err)
	}
	if !m.mayAutoMatch(ctx, 1, DefaultProvider) {
		t.Fatal("a MangaBaka match kept AniList from matching the title")
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: DefaultProvider, ProviderID: "20"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if m.mayAutoMatch(ctx, 1, DefaultProvider) {
		t.Fatal("a title already matched on AniList would be matched again")
	}
}

func TestUnlinkingStaysUntilAMatchIsPickedByHand(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: DefaultProvider, ProviderID: "20", PrimaryTitle: "Tower Climber"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Unlink(ctx, 1, DefaultProvider); err != nil {
		t.Fatal(err)
	}
	if m.mayAutoMatch(ctx, 1, DefaultProvider) {
		t.Fatal("an unlinked title would be matched again automatically")
	}
	states, err := m.Providers(ctx, 1, Manga)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 || states[0].Link != nil || !states[0].Dismissed || states[1].Dismissed {
		t.Fatalf("states %+v, want AniList unlinked and dismissed, MangaBaka untouched", states)
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: DefaultProvider, ProviderID: "21", PrimaryTitle: "Tower Climber"}, 1, true); err != nil {
		t.Fatal(err)
	}
	states, _ = m.Providers(ctx, 1, Manga)
	if states[0].Dismissed || states[0].Link == nil || states[0].Link.Title != "Tower Climber" {
		t.Fatalf("after picking a match: %+v, want it linked, named and no longer dismissed", states[0])
	}
}

func TestMangaBakaSeriesBecomeCandidates(t *testing.T) {
	var s MangaBakaSeries
	if err := json.Unmarshal([]byte(`{
		"id": 2060, "type": "manhwa", "status": "releasing", "content_rating": "suggestive",
		"titles": [
			{"language": "ko", "traits": ["native"], "title": "전지적 독자 시점", "is_primary": true},
			{"language": "en", "traits": ["official"], "title": "Omniscient Reader's Viewpoint", "is_primary": true},
			{"language": "en", "traits": [], "title": "ORV", "is_primary": false}
		],
		"cover": {"url_template": "https://cdn.example/w{width}/abc.{format}"},
		"authors": ["Singsyong"],
		"published": {"start_date": "2020-05-26"},
		"tags": [
			{"name": "Action", "is_genre": true, "is_spoiler": false, "weight": "defining"},
			{"name": "Apocalypse", "is_genre": false, "is_spoiler": false, "weight": "core"},
			{"name": "Twist", "is_genre": false, "is_spoiler": true, "weight": "incidental"}
		]
	}`), &s); err != nil {
		t.Fatal(err)
	}
	c := s.Candidate()
	if c.Provider != MangaBakaProvider || c.ProviderID != "2060" || c.URL != "https://mangabaka.org/2060" || c.PrimaryTitle != "Omniscient Reader's Viewpoint" {
		t.Errorf("id %q url %q title %q", c.ProviderID, c.URL, c.PrimaryTitle)
	}
	if c.CoverURL != "https://cdn.example/w480/abc.jpg" || c.Status != "Ongoing" || c.StartYear != 2020 || c.IsAdult {
		t.Errorf("cover %q status %q year %d adult %v", c.CoverURL, c.Status, c.StartYear, c.IsAdult)
	}
	if len(c.Genres) != 1 || c.Genres[0] != "Action" || len(c.Tags) != 2 || c.Tags[0].Weight != 75 || !c.Tags[1].Spoiler {
		t.Errorf("genres %v tags %+v", c.Genres, c.Tags)
	}
	if len(c.Names) != 3 || c.Names[0].Kind != "native" || c.Names[2].Kind != "synonym" {
		t.Errorf("names %+v", c.Names)
	}
}

func TestAutomaticMatchesLeaveHandPicksAndUnlinksAlone(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: DefaultProvider, ProviderID: "21"}, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: DefaultProvider, ProviderID: "30"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if l, err := m.Link(ctx, 1); err != nil || l.ProviderID != "21" || l.Locked == 0 {
		t.Fatalf("link %+v (%v), want the match picked by hand", l, err)
	}
	if err := m.Unlink(ctx, 1, DefaultProvider); err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: DefaultProvider, ProviderID: "30"}, 0.9, false); err != nil {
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
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: MangaBakaProvider, ProviderID: "10", CoverURL: "https://mb/c.jpg"}, 0.95, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: DefaultProvider, ProviderID: "20", CoverURL: "https://al/c.jpg"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if c := cover(); c != "https://mb/c.jpg" {
		t.Fatalf("cover %q, want the first match's", c)
	}
	if err := m.Unlink(ctx, 1, MangaBakaProvider); err != nil {
		t.Fatal(err)
	}
	if c := cover(); c != "https://al/c.jpg" {
		t.Fatalf("cover %q after unlinking, want the remaining match's", c)
	}
	if err := m.Unlink(ctx, 1, DefaultProvider); err != nil {
		t.Fatal(err)
	}
	if c := cover(); c != "" {
		t.Fatalf("cover %q after unlinking every match, want none", c)
	}
}

type stubProvider struct {
	found   []Candidate
	fetched int
}

func (p *stubProvider) Key() string { return MangaBakaProvider }

func (p *stubProvider) Search(context.Context, string, ContentType) ([]Candidate, error) {
	return p.found, nil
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

func TestAddedTitlesAreMatchedOnMangaBaka(t *testing.T) {
	named := func(id, name, aniList string) Candidate {
		return Candidate{Provider: MangaBakaProvider, ProviderID: id, PrimaryTitle: name, Names: []titlematch.Name{{Text: name}}, AniListID: aniList}
	}
	stub := &stubProvider{found: []Candidate{named("1", "Tower Climber", "99"), named("2", "Tap Tower", "20")}}
	on := true
	m, ctx := newTestManager(t)
	m.settings.MangaBaka = func() bool { return on }
	m.providers[MangaBakaProvider] = stub
	if _, err := m.applyCandidate(ctx, 1, Candidate{Provider: DefaultProvider, ProviderID: "20"}, 1, true); err != nil {
		t.Fatal(err)
	}

	on = false
	m.AutoEnrich(ctx, 1)
	if !m.mayAutoMatch(ctx, 1, MangaBakaProvider) {
		t.Fatal("a title was matched on MangaBaka with MangaBaka turned off")
	}

	on = true
	m.AutoEnrich(ctx, 1)
	link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: 1, Provider: MangaBakaProvider})
	if err != nil {
		t.Fatal(err)
	}
	if link.ProviderID != "2" || link.Confidence != 1 {
		t.Fatalf("matched series %s at %.2f, want the one tied to the AniList match", link.ProviderID, link.Confidence)
	}
	if tags, _ := m.q.ListTagsWithWeightForMedia(ctx, 1); len(tags) == 0 || stub.fetched != 1 {
		t.Fatalf("the match was not fetched whole: %d tags, %d fetches", len(tags), stub.fetched)
	}

	if err := m.Unlink(ctx, 1, DefaultProvider); err != nil {
		t.Fatal(err)
	}
	if err := m.Unlink(ctx, 1, MangaBakaProvider); err != nil {
		t.Fatal(err)
	}
	if err := m.AllowAutomatic(ctx, 1, MangaBakaProvider); err != nil {
		t.Fatal(err)
	}
	if link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: 1, Provider: MangaBakaProvider}); err != nil || link.ProviderID != "1" {
		t.Fatalf("without an AniList match the title should match by name, got %+v %v", link, err)
	}
}
