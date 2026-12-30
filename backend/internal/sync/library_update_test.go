package sync

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"testing"

	"google.golang.org/grpc"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
)

type flakyServer struct {
	sandboxv1.UnimplementedExtensionServiceServer
	mu        sync.Mutex
	deadCalls int
}

func (s *flakyServer) GetChapters(_ context.Context, r *sandboxv1.EntryRequest) (*sandboxv1.ChapterList, error) {
	if r.ExtensionId == "dead.src" {
		s.mu.Lock()
		s.deadCalls++
		s.mu.Unlock()
		return nil, errors.New("connect timed out")
	}
	return &sandboxv1.ChapterList{Chapters: []*sandboxv1.ChapterSummary{{SourceChapterId: r.SourceEntryId + "/1", Name: "Chapter 1", Number: 1}}}, nil
}

// A source that keeps failing is given up on, and the other sources still update.
func TestUpdateSkipsDownSource(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	ctx := context.Background()
	stmts := []string{
		`INSERT INTO repositories (index_url, name) VALUES ('https://example.com/index.json', 'Example')`,
		`INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed) VALUES
			(1, 1, 'dead.src', 'Dead', '1', 'manga', 'en', 'd.apk', 1), (2, 1, 'live.src', 'Live', '1', 'manga', 'en', 'l.apk', 1)`,
	}
	var ids []int64
	for id := int64(1); id <= 7; id++ {
		ext, pkg := int64(1), "dead.src"
		if id%3 == 0 {
			ext, pkg = 2, "live.src"
		}
		stmts = append(stmts,
			fmt.Sprintf(`INSERT INTO media (id, extension_id, extension_name, external_id, content_type, title, added_at) VALUES (%d, %d, 'x', '/%d', 'manga', 'T%d', CURRENT_TIMESTAMP)`, id, ext, id, id),
			fmt.Sprintf(`INSERT INTO media_sources (media_id, extension_id, package_name, external_id, priority) VALUES (%d, %d, '%s', '/%d', 0)`, id, ext, pkg, id),
		)
		ids = append(ids, id)
	}
	for _, q := range stmts {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &flakyServer{}
	srv := grpc.NewServer()
	sandboxv1.RegisterExtensionServiceServer(srv, fake)
	go srv.Serve(lis)
	defer srv.Stop()
	c, err := sandbox.NewClient(lis.Addr().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	s := New(conn, sqlcgen.New(conn), dir, dir)
	s.updateSources(ctx, func(context.Context) (*sandbox.Client, error) { return c, nil }, ids)

	p := s.LibraryUpdateStatus()
	if fake.deadCalls != sourceDownAfter {
		t.Errorf("dead source called %d times, want %d", fake.deadCalls, sourceDownAfter)
	}
	if p.Done != 7 || len(p.FailedTitles) != 5 {
		t.Errorf("done %d, failed %d; want 7, 5", p.Done, len(p.FailedTitles))
	}
}
