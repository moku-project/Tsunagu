package graph

import (
	"context"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sync"
	"tsunagu/backend/internal/titles"
)

// A title is found by any name it goes by, and other library titles with its name are suggested as
// duplicates until dismissed.
func TestTitleNamesSearchAndDuplicates(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, s := range []string{
		`INSERT INTO repositories (id, index_url) VALUES (1, 'https://example.com/index.json')`,
		`INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed)
			VALUES (1, 1, 'src.a', 'A', '1', 'manga', 'en', 'a.apk', 1), (2, 1, 'src.b', 'B', '1', 'manga', 'en', 'b.apk', 1)`,
	} {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	q := sqlcgen.New(conn)
	store := titles.New(conn)
	add := func(ext int64, pkg, id, name string) sqlcgen.Medium {
		m, _, err := store.ForSource(ctx, titles.Listing{
			Extension: sqlcgen.Extension{ID: ext, PackageName: pkg, Name: pkg, ContentType: "manga"}, ExternalID: id, Title: name,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.AddMediaToLibrary(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		return m
	}
	pokemon := add(1, "src.a", "/a", "Pokémon Adventures")
	if _, err := store.Attach(ctx, pokemon.ID, titles.Listing{
		Extension: sqlcgen.Extension{ID: 2, PackageName: "src.b", Name: "B", ContentType: "manga"}, ExternalID: "/b", Title: "Pocket Monsters SPECIAL",
	}, false); err != nil {
		t.Fatal(err)
	}
	again := add(2, "src.b", "/again", "Pokemon Adventures")

	inLibrary := true
	found, _, err := sync.New(conn, q, t.TempDir(), t.TempDir()).QueryLibrary(ctx, sync.LibraryQuery{InLibrary: &inLibrary, Search: "pocket monsters", Limit: 10})
	if err != nil || len(found) != 1 || found[0].ID != pokemon.ID {
		t.Fatalf("search by the second source's name: %+v %v", found, err)
	}

	r := &Resolver{DB: conn, Q: q}
	names, err := (&mediaResolver{r}).Names(WithLoaders(ctx, q), toMedia(pokemon))
	if err != nil || len(names) != 2 || names[0].Origin != "source" || names[0].SourceID == nil {
		t.Fatalf("names: %+v %v", names, err)
	}

	id := func(m sqlcgen.Medium) string { return toMedia(m).ID }
	dups, err := (&queryResolver{r}).DuplicateTitles(ctx, id(pokemon), nil)
	if err != nil || len(dups) != 1 || dups[0].Media.ID != id(again) || dups[0].Certain || dups[0].Score != 1 {
		t.Fatalf("duplicates: %+v %v", dups, err)
	}
	pairs, err := (&queryResolver{r}).DuplicateSuggestions(ctx, nil)
	if err != nil || len(pairs) != 1 {
		t.Fatalf("suggestions: %+v %v", pairs, err)
	}
	if ok, err := (&mutationResolver{r}).DismissDuplicate(ctx, id(again), id(pokemon)); err != nil || !ok {
		t.Fatalf("dismiss: %v", err)
	}
	if dups, err := (&queryResolver{r}).DuplicateTitles(ctx, id(pokemon), nil); err != nil || len(dups) != 0 {
		t.Fatalf("duplicates after dismissing: %+v %v", dups, err)
	}
	if pairs, err := (&queryResolver{r}).DuplicateSuggestions(ctx, nil); err != nil || len(pairs) != 0 {
		t.Fatalf("suggestions after dismissing: %+v %v", pairs, err)
	}
}
