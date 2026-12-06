package sync

import (
	"context"
	"path/filepath"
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
