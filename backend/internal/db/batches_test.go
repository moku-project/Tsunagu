package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestLetWritersInLetsAWriteThroughABulkPass(t *testing.T) {
	conn, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
			tx.Commit()
			if !LetWritersIn(ctx) {
				return
			}
		}
	}()
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	_, err = conn.Exec(`INSERT INTO app_settings (key, value) VALUES ('t', '1')`)
	stop()
	<-done
	if err != nil {
		t.Fatalf("write during the bulk pass: %v", err)
	}
	if waited := time.Since(start); waited > time.Second {
		t.Errorf("write waited %s for the bulk pass", waited)
	}
}
