package anilistrl

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Callers that gave up used to keep the slots they booked, so the next caller
// waited behind all of them.
func TestAbandonedWaitsDontHoldSlots(t *testing.T) {
	l := NewLimiter(100 * time.Millisecond)
	if err := l.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
			defer cancel()
			_ = l.Wait(ctx)
		}()
	}
	wg.Wait()

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := l.Wait(ctx); err != nil {
		t.Fatalf("wait behind abandoned callers: %v (after %s)", err, time.Since(start))
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("waited %s, want about one gap", d)
	}
}

func TestWaitSpacesRequests(t *testing.T) {
	l := NewLimiter(50 * time.Millisecond)
	start := time.Now()
	for i := 0; i < 4; i++ {
		if err := l.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Fatalf("4 requests in %s, want at least 3 gaps", d)
	}
}

func TestGoBoundsConcurrency(t *testing.T) {
	var running, peak atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		Go(time.Second, func(ctx context.Context) {
			defer wg.Done()
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			running.Add(-1)
		})
	}
	wg.Wait()
	if p := peak.Load(); p > enrichWorkers {
		t.Fatalf("%d jobs ran at once, want at most %d", p, enrichWorkers)
	}
}
