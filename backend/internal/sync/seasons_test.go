package sync

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"google.golang.org/grpc"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
)

type seasonsServer struct {
	sandboxv1.UnimplementedExtensionServiceServer
	series   map[string]bool
	mu       sync.Mutex
	episodes []string
}

func (s *seasonsServer) GetDetails(_ context.Context, r *sandboxv1.EntryRequest) (*sandboxv1.EntryDetails, error) {
	return &sandboxv1.EntryDetails{SourceEntryId: r.SourceEntryId, Title: r.SourceEntryId, HasSeasons: s.series[r.SourceEntryId]}, nil
}

func (s *seasonsServer) GetEpisodes(_ context.Context, r *sandboxv1.EntryRequest) (*sandboxv1.EpisodeList, error) {
	s.mu.Lock()
	s.episodes = append(s.episodes, r.SourceEntryId)
	s.mu.Unlock()
	return &sandboxv1.EpisodeList{Episodes: []*sandboxv1.EpisodeSummary{{SourceEpisodeId: r.SourceEntryId + "/1", Name: "Episode 1", Number: 1}}}, nil
}

// A source learns whether it's a series before its first episode sync, and a series syncs no episodes of its own.
func TestSeriesSyncsNoEpisodes(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO repositories (index_url, name) VALUES ('https://example.com/index.json', 'Example')`,
		`INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed) VALUES (1, 1, 'anime.src', 'Anime', '1', 'anime', 'en', 'x.apk', 1)`,
		`INSERT INTO media (id, extension_id, extension_name, external_id, content_type, title, added_at) VALUES
			(1, 1, 'Anime', '/series', 'anime', 'Series', CURRENT_TIMESTAMP), (2, 1, 'Anime', '/season-1', 'anime', 'Season 1', CURRENT_TIMESTAMP)`,
		`INSERT INTO media_sources (id, media_id, extension_id, package_name, external_id, priority) VALUES (1, 1, 1, 'anime.src', '/series', 0), (2, 2, 1, 'anime.src', '/season-1', 0)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &seasonsServer{series: map[string]bool{"/series": true}}
	srv := grpc.NewServer()
	sandboxv1.RegisterExtensionServiceServer(srv, fake)
	go srv.Serve(lis)
	defer srv.Stop()
	c, err := sandbox.NewClient(lis.Addr().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	q := sqlcgen.New(conn)
	s := New(conn, q, dir, dir)
	for _, id := range []int64{1, 2} {
		if _, err := s.SyncChapters(ctx, c, id); err != nil {
			t.Fatal(err)
		}
	}
	fake.mu.Lock()
	asked := slices.Clone(fake.episodes)
	fake.mu.Unlock()
	if len(asked) != 1 || asked[0] != "/season-1" {
		t.Errorf("episodes were asked of %v, want only the season", asked)
	}
	for id, want := range map[int64]bool{1: true, 2: false} {
		src, err := q.GetMediaSource(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !src.HasSeasons.Valid || src.HasSeasons.Bool != want {
			t.Errorf("source %d has_seasons = %v, want %v", id, src.HasSeasons, want)
		}
	}
	if chapters, _ := q.ListChaptersByMedia(ctx, 1); len(chapters) != 0 {
		t.Errorf("the series got %d episodes of its own", len(chapters))
	}
}
