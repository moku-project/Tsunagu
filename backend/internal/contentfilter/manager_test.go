package contentfilter

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

func TestRuleChangesReturnOnceTheLibraryIsRanked(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO repositories (index_url, name) VALUES ('https://example.com/index.json', 'Example')`,
		`INSERT INTO extensions (repository_id, package_name, name, version, content_type, lang, apk_url, installed) VALUES (1, 'example.source', 'Example', '1', 'manga', 'en', 'x.apk', 1)`,
		`INSERT INTO media (id, extension_id, external_id, content_type, title, added_at) VALUES (1, 1, '/a', 'manga', 'Zzblocked Story', CURRENT_TIMESTAMP), (2, 1, '/b', 'manga', 'Fine Story', CURRENT_TIMESTAMP)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := New(ctx, sqlcgen.New(conn))
	if err != nil {
		t.Fatal(err)
	}
	rank := func(id int) sql.NullInt64 {
		var r sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT content_block_rank FROM media WHERE id = ?`, id).Scan(&r); err != nil {
			t.Fatal(err)
		}
		return r
	}

	// Concurrent calls share passes; every one must still see its own change applied.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := mgr.RecomputeAll(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	rule, err := mgr.AddRule(ctx, "custom", "title", "zzblocked", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if r := rank(1); !r.Valid || r.Int64 != 2 {
		t.Fatalf("blocked title ranked %+v right after AddRule", r)
	}
	if r := rank(2); r.Valid {
		t.Fatalf("other title ranked %+v", r)
	}

	if err := mgr.RemoveRule(ctx, rule.ID); err != nil {
		t.Fatal(err)
	}
	if r := rank(1); r.Valid && r.Int64 == 2 {
		t.Fatalf("title still blocked right after RemoveRule: %+v", r)
	}
}

// Browsed titles are listed by genre too, so a rule change ranks those with genres as well.
func TestRuleChangesRankBrowsedTitlesWithGenres(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO media (id, external_id, content_type, title) VALUES (1, '/a', 'manga', 'Browsed'), (2, '/b', 'manga', 'Bare')`,
		`INSERT INTO genres (id, name) VALUES (1, 'Zzgenre')`,
		`INSERT INTO media_genres (media_id, genre_id) VALUES (1, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := New(ctx, sqlcgen.New(conn))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.AddRule(ctx, "custom", "genre", "zzgenre", 0, 2); err != nil {
		t.Fatal(err)
	}
	var r sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT content_block_rank FROM media WHERE id = 1`).Scan(&r); err != nil {
		t.Fatal(err)
	}
	if !r.Valid || r.Int64 != 2 {
		t.Fatalf("browsed title with a blocked genre ranked %+v", r)
	}
}

func TestATitleAProviderMarksAdultIsHidden(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO media (id, external_id, content_type, title, added_at, content_block_rank) VALUES (1, 'a', 'manga', 'Quiet Title', CURRENT_TIMESTAMP, NULL), (2, 'b', 'manga', 'Other Title', CURRENT_TIMESTAMP, 3)`,
		`INSERT INTO metadata_records (media_id, provider, is_adult) VALUES (1, 'mangabaka', 1), (2, 'anilist', 0)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := New(ctx, sqlcgen.New(conn))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.RecomputeAll(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]sql.NullInt64{1: {Int64: int64(Moderate), Valid: true}, 2: {}} {
		var r sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT content_block_rank FROM media WHERE id = ?`, id).Scan(&r); err != nil {
			t.Fatal(err)
		}
		if r != want {
			t.Errorf("title %d ranked %+v, want %+v", id, r, want)
		}
	}
}
