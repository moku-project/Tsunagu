package metadata

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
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
	return NewManager(conn, sqlcgen.New(conn)), context.Background()
}

func TestAMangaBakaMatchDoesNotStopAniListMatching(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, MangaBakaProvider, Candidate{ProviderID: "10", PrimaryTitle: "Tower Climber"}, 0.95, false); err != nil {
		t.Fatal(err)
	}
	if !m.mayAutoMatch(ctx, 1) {
		t.Fatal("a MangaBaka match kept AniList from matching the title")
	}
	if _, err := m.applyCandidate(ctx, 1, DefaultProvider, Candidate{ProviderID: "20"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if m.mayAutoMatch(ctx, 1) {
		t.Fatal("a title already matched on AniList would be matched again")
	}
}

func TestUnlinkingStaysUntilAMatchIsPickedByHand(t *testing.T) {
	m, ctx := newTestManager(t)
	if _, err := m.applyCandidate(ctx, 1, DefaultProvider, Candidate{ProviderID: "20", PrimaryTitle: "Tower Climber"}, 0.9, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Unlink(ctx, 1, DefaultProvider); err != nil {
		t.Fatal(err)
	}
	if m.mayAutoMatch(ctx, 1) {
		t.Fatal("an unlinked title would be matched again automatically")
	}
	states, err := m.Providers(ctx, 1, Manga)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 || states[0].Link != nil || !states[0].Dismissed || states[1].Dismissed {
		t.Fatalf("states %+v, want AniList unlinked and dismissed, MangaBaka untouched", states)
	}
	if _, err := m.applyCandidate(ctx, 1, DefaultProvider, Candidate{ProviderID: "21", PrimaryTitle: "Tower Climber"}, 1, true); err != nil {
		t.Fatal(err)
	}
	states, _ = m.Providers(ctx, 1, Manga)
	if states[0].Dismissed || states[0].Link == nil || states[0].Link.Title != "Tower Climber" {
		t.Fatalf("after picking a match: %+v, want it linked, named and no longer dismissed", states[0])
	}
}

func TestMangaBakaSeriesBecomeCandidates(t *testing.T) {
	var s mbSeries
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
	c := s.candidate()
	if c.ProviderID != "2060" || c.URL != "https://mangabaka.org/2060" || c.PrimaryTitle != "Omniscient Reader's Viewpoint" {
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
