package server

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/mokusync"
)

func TestASyncPortInUseFallsBackToTheSamePortEveryStart(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	e, err := mokusync.Open(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	start := func() int {
		s := &Server{}
		if err := s.listenForPeers(ctx, e, busy.Addr().String(), false); err != nil {
			t.Fatal(err)
		}
		for _, stop := range s.cleanups {
			stop()
		}
		return e.FallbackPort(ctx)
	}
	first := start()
	if first == 0 {
		t.Fatal("no fallback port remembered")
	}
	if again := start(); again != first {
		t.Errorf("restart listened on port %d, want %d again", again, first)
	}
}
