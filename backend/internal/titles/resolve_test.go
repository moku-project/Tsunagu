package titles_test

import (
	"database/sql"
	"testing"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titles"
)

func (f *fixture) tags(mediaID int64) []string {
	f.t.Helper()
	rows, err := f.q.ListTagsWithWeightForMedia(f.ctx, mediaID)
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return out
}

func (f *fixture) record(mediaID int64, description string, tags ...sqlcgen.AddMetadataTagParams) {
	f.t.Helper()
	if err := f.q.UpsertMetadataRecord(f.ctx, sqlcgen.UpsertMetadataRecordParams{
		MediaID: mediaID, Provider: "anilist", Description: sql.NullString{String: description, Valid: description != ""},
	}); err != nil {
		f.t.Fatal(err)
	}
	for _, t := range tags {
		t.MediaID, t.Provider = mediaID, "anilist"
		if err := f.q.AddMetadataTag(f.ctx, t); err != nil {
			f.t.Fatal(err)
		}
	}
	f.resolve(mediaID)
}

func (f *fixture) resolve(mediaID int64) {
	f.t.Helper()
	if err := titles.Resolve(f.ctx, f.q, mediaID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) description(mediaID int64) string {
	f.t.Helper()
	rows, err := f.q.ListDescriptionsByMediaIDs(f.ctx, []int64{mediaID})
	if err != nil || len(rows) != 1 {
		f.t.Fatal(err, rows)
	}
	return rows[0].Description
}

func TestAProviderDescriptionWinsOverTheSources(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "1", "Frieren")
	if got := f.description(m.ID); got != "Frieren description" {
		t.Fatalf("description = %q, want the source's", got)
	}
	f.record(m.ID, "From AniList")
	if got := f.description(m.ID); got != "From AniList" {
		t.Fatalf("description = %q, want AniList's", got)
	}
	// A later details fetch from the source doesn't take it back.
	if _, _, err := f.store.ForSource(f.ctx, f.listing("src.a", "1", "Frieren")); err != nil {
		t.Fatal(err)
	}
	if got := f.description(m.ID); got != "From AniList" {
		t.Fatalf("after a source refresh description = %q, want AniList's", got)
	}
	f.exec(`DELETE FROM metadata_records WHERE media_id = ?`, m.ID)
	f.resolve(m.ID)
	if got := f.description(m.ID); got != "Frieren description" {
		t.Fatalf("without the record description = %q, want the source's", got)
	}
}

func TestGenresAndTagsAreMergedOntoTheVocabulary(t *testing.T) {
	f := newFixture(t)
	l := f.listing("src.a", "1", "Dungeon Meshi")
	l.Genres = []string{"sci-fi", "Shonen", "Cooking", "Gourmet"}
	m, _, err := f.store.ForSource(f.ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	f.record(m.ID, "",
		sqlcgen.AddMetadataTagParams{Name: "Science Fiction", Role: titles.RoleGenre},
		sqlcgen.AddMetadataTagParams{Name: "Comedy", Role: titles.RoleGenre},
		sqlcgen.AddMetadataTagParams{Name: "Food", Role: titles.RoleTag, Weight: 90},
		sqlcgen.AddMetadataTagParams{Name: "Dungeon", Role: titles.RoleTag, Weight: 80},
		sqlcgen.AddMetadataTagParams{Name: "Twist Ending", Role: titles.RoleTag, Weight: 70, Spoiler: true},
	)
	same(t, "genres", f.genres(m.ID), []string{"Comedy", "Cooking", "Sci-Fi", "Shounen"})
	// Cooking is already a genre, and the spoiler is left out.
	same(t, "tags", f.tags(m.ID), []string{"Dungeon"})
}

func TestATitleWithNoGenresTakesThemFromItsTags(t *testing.T) {
	f := newFixture(t)
	m, _, err := f.store.ForSource(f.ctx, f.listing("src.a", "1", "Frieren"))
	if err != nil {
		t.Fatal(err)
	}
	f.record(m.ID, "",
		sqlcgen.AddMetadataTagParams{Name: "fantasy", Role: titles.RoleTag},
		sqlcgen.AddMetadataTagParams{Name: "elves", Role: titles.RoleTag},
	)
	same(t, "genres", f.genres(m.ID), []string{"Fantasy"})
	same(t, "tags", f.tags(m.ID), []string{"Elves"})
	f.record(m.ID, "", sqlcgen.AddMetadataTagParams{Name: "Adventure", Role: titles.RoleGenre})
	same(t, "genres once a provider names one", f.genres(m.ID), []string{"Adventure"})
	same(t, "tags once a provider names a genre", f.tags(m.ID), []string{"Elves", "Fantasy"})
}

func TestARefreshFromTheSourceKeepsTheProvidersGenres(t *testing.T) {
	f := newFixture(t)
	l := f.listing("src.a", "1", "Vinland Saga")
	l.Genres = []string{"Action"}
	m, _, err := f.store.ForSource(f.ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	f.record(m.ID, "", sqlcgen.AddMetadataTagParams{Name: "Drama", Role: titles.RoleGenre})
	l.Genres = []string{"Historical"}
	if _, _, err := f.store.ForSource(f.ctx, l); err != nil {
		t.Fatal(err)
	}
	same(t, "genres", f.genres(m.ID), []string{"Drama", "Historical"})
}

func TestASearchsGenresDontReplaceTheDetails(t *testing.T) {
	f := newFixture(t)
	l := f.listing("src.a", "1", "Berserk")
	l.Genres = []string{"Horror"}
	m, _, err := f.store.ForSource(f.ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	search := titles.Listing{Extension: f.exts["src.a"], ExternalID: "1", Title: "Berserk", Genres: []string{"Action"}}
	found, err := f.store.ForSources(f.ctx, []titles.Listing{search})
	if err != nil {
		t.Fatal(err)
	}
	if found[0].GenresAdded {
		t.Error("a search reported adding genres to a title whose source already had them")
	}
	same(t, "genres", f.genres(m.ID), []string{"Horror"})
}

func TestGenresFollowTheActiveSource(t *testing.T) {
	f := newFixture(t)
	la := f.listing("src.a", "1", "Monster")
	la.Genres = []string{"Mystery"}
	m, _, err := f.store.ForSource(f.ctx, la)
	if err != nil {
		t.Fatal(err)
	}
	lb := f.listing("src.b", "9", "Monster")
	lb.Genres = []string{"Thriller"}
	srcB, err := f.store.Attach(f.ctx, m.ID, lb, false)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "genres before switching", f.genres(m.ID), []string{"Mystery"})
	if _, err := f.store.SetActive(f.ctx, srcB.ID); err != nil {
		t.Fatal(err)
	}
	same(t, "genres after switching", f.genres(m.ID), []string{"Thriller"})
}

func TestMergingKeepsTheMatchedProvidersRecord(t *testing.T) {
	f := newFixture(t)
	into, _ := f.title("src.a", "1", "Blame!")
	from, _ := f.title("src.b", "2", "Blame!")
	f.link(from.ID, "100")
	f.record(from.ID, "Cyberpunk", sqlcgen.AddMetadataTagParams{Name: "Sci-Fi", Role: titles.RoleGenre})
	if err := f.store.Merge(f.ctx, into.ID, from.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := f.description(into.ID); got != "Cyberpunk" {
		t.Fatalf("description = %q, want the merged title's AniList record", got)
	}
	same(t, "genres", f.genres(into.ID), []string{"Sci-Fi"})
}

func TestResolveAllRunsOncePerVocabulary(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "1", "Pluto")
	f.exec(`INSERT INTO genres (name) VALUES ('sci-fi')`)
	f.exec(`INSERT INTO media_genres (media_id, genre_id) SELECT ?, id FROM genres WHERE name = 'sci-fi'`, m.ID)
	f.exec(`INSERT INTO media_source_genres (source_id, name) SELECT id, 'sci-fi' FROM media_sources WHERE media_id = ?`, m.ID)
	ran, err := f.store.ResolveAll(f.ctx)
	if err != nil || !ran {
		t.Fatalf("first ResolveAll = %v, %v; want it to run", ran, err)
	}
	same(t, "genres", f.genres(m.ID), []string{"Sci-Fi"})
	if n := f.int(`SELECT COUNT(*) FROM genres WHERE name = 'sci-fi'`); n != 0 {
		t.Error("the unused old spelling was kept")
	}
	if ran, err := f.store.ResolveAll(f.ctx); err != nil || ran {
		t.Fatalf("second ResolveAll = %v, %v; want it skipped", ran, err)
	}
}

func TestTheSourcesStatusWinsOverAProviders(t *testing.T) {
	f := newFixture(t)
	m, src := f.title("src.a", "1", "Frieren")
	f.exec(`UPDATE media_sources SET status = 'Completed' WHERE id = ?`, src.ID)
	if err := f.q.UpsertMetadataRecord(f.ctx, sqlcgen.UpsertMetadataRecordParams{
		MediaID: m.ID, Provider: "mangabaka", Status: sql.NullString{String: "Ongoing", Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	f.resolve(m.ID)
	status := func() string {
		got, err := f.q.GetMedia(f.ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Status.String
	}
	if got := status(); got != "Completed" {
		t.Fatalf("status = %q, want the source's", got)
	}
	f.exec(`UPDATE media_sources SET status = NULL WHERE id = ?`, src.ID)
	f.resolve(m.ID)
	if got := status(); got != "Ongoing" {
		t.Fatalf("without a source status = %q, want the provider's", got)
	}
}
