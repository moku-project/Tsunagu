package sync

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

// Titles imported together share added_at; paging through them must return each once.
func TestLibraryPagesReturnEveryTitleOnce(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for i := 0; i < 7; i++ {
		if _, err := conn.ExecContext(ctx, `INSERT INTO media (external_id, content_type, title, added_at)
			VALUES (?, 'manga', 'T', '2026-01-01 00:00:00')`, "local:"+string(rune('a'+i))); err != nil {
			t.Fatal(err)
		}
	}
	s := New(conn, sqlcgen.New(conn), t.TempDir(), t.TempDir())
	inLibrary := true
	seen := map[int64]int{}
	for offset := 0; ; offset += 3 {
		rows, total, err := s.QueryLibrary(ctx, LibraryQuery{InLibrary: &inLibrary, Limit: 3, Offset: offset})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range rows {
			seen[m.ID]++
		}
		if offset+len(rows) >= total {
			break
		}
	}
	if len(seen) != 7 {
		t.Fatalf("paging returned %d distinct titles, want 7: %v", len(seen), seen)
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("title %d returned %d times", id, n)
		}
	}
}

func TestTitlesByGenreNameStatusAndFilter(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO media (id, external_id, content_type, title, status, added_at, content_block_rank) VALUES
			(1, '/1', 'manga', 'Browsed Both', 'Hiatus', NULL, NULL),
			(2, '/2', 'manga', 'Library Action', 'Ongoing', '2026-01-01 00:00:00', NULL),
			(3, '/3', 'anime', 'Browsed Drama', 'Ongoing', NULL, NULL),
			(4, '/4', 'manga', 'Hidden Action', 'Ongoing', NULL, 1)`,
		`INSERT INTO genres (id, name) VALUES (1, 'Action'), (2, 'drama'), (3, 'Isekai')`,
		`INSERT INTO media_genres (media_id, genre_id) VALUES (1, 1), (1, 2), (2, 1), (3, 2), (4, 1), (2, 3)`,
		`INSERT INTO tags (id, name) VALUES (1, 'Isekai')`,
		`INSERT INTO media_tags (media_id, tag_id) VALUES (3, 1), (4, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s := New(conn, sqlcgen.New(conn), t.TempDir(), t.TempDir())
	ids := func(q LibraryQuery) []int64 {
		t.Helper()
		q.SortBy, q.Ascending, q.ContentFilterRank = "library_first", true, 1
		rows, total, err := s.QueryLibrary(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, m := range rows {
			out = append(out, m.ID)
		}
		if total != len(out) {
			t.Fatalf("total %d for %v", total, out)
		}
		return out
	}
	for _, c := range []struct {
		name string
		q    LibraryQuery
		want []int64
	}{
		{"one genre, library first, filtered out hidden", LibraryQuery{GenreNames: []string{"action"}}, []int64{2, 1}},
		{"every genre", LibraryQuery{GenreNames: []string{"Action", "Drama"}}, []int64{1}},
		{"any genre", LibraryQuery{GenreNames: []string{"Action", "Drama"}, AnyGenre: true}, []int64{2, 1, 3}},
		{"a genre on one title and a tag on another", LibraryQuery{GenreNames: []string{"isekai"}}, []int64{2, 3}},
		{"content type", LibraryQuery{GenreNames: []string{"Drama"}, ContentType: "anime"}, []int64{3}},
		{"status spelled as Moku does", LibraryQuery{GenreNames: []string{"Action"}, Statuses: []string{"HIATUS"}}, []int64{1}},
		{"status spelled as a source does", LibraryQuery{GenreNames: []string{"Action"}, Statuses: []string{"ON_HIATUS"}}, []int64{1}},
	} {
		if got := ids(c.q); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}

	counts, err := s.TitleTags(ctx, "", "", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []TagCount{{"Action", 2}, {"Isekai", 2}, {"drama", 2}}
	if !slices.Equal(counts, want) {
		t.Errorf("tag counts: got %v, want %v", counts, want)
	}
	if found, err := s.TitleTags(ctx, "anime", "ISE", 1, 10); err != nil || !slices.Equal(found, []TagCount{{"Isekai", 1}}) {
		t.Errorf("searched tag counts: got %v %v", found, err)
	}
}
