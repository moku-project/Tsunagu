package metadata

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

// failsOn errors for one title's name and finds nothing for the rest.
type failsOn struct {
	name     string
	mu       sync.Mutex
	searched map[string]int
}

func (f *failsOn) Search(_ context.Context, q string, _ ContentType) ([]Candidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searched[q]++
	if q == f.name {
		return nil, errors.New("500 Internal Server Error")
	}
	return nil, nil
}

func (f *failsOn) Fetch(context.Context, string) (*Candidate, error) {
	return nil, errors.New("unused")
}

func TestBackfillMovesPastATitleThatKeepsFailing(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		conn, err := db.Open(filepath.Join(dir, "t.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.Exec(`INSERT INTO media (id, external_id, content_type, title, last_viewed_at) VALUES
			(1, 'a', 'anime', 'Broken Title', '2030-01-01'),
			(2, 'b', 'anime', 'Fine Title', '2020-01-01')`); err != nil {
			t.Fatal(err)
		}
		f := &failsOn{name: "Broken Title", searched: map[string]int{}}
		m := NewManager(conn, sqlcgen.New(conn), []Source{{Key: AniList, Label: "AniList", Covers: []ContentType{Anime}, Browsed: []ContentType{Anime}, Lookup: f, Backfill: true}}, noRerank{})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { m.backfill(ctx, m.sources[0]); close(done) }()
		time.Sleep(3 * time.Hour)
		cancel()
		<-done
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.searched["Broken Title"] != 1 || f.searched["Fine Title"] == 0 {
			t.Fatalf("searches over 3 hours: %v; the failing title should be tried once and the next one reached", f.searched)
		}
	})
}
