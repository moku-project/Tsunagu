package anilistrl

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

const minGap = 3 * time.Second

// ErrRateLimited is returned by callers once AniList has rate-limited a
// request and a single retry still failed, so the caller can stop working
// through a whole batch instead of hitting the same wall on every item.
var ErrRateLimited = errors.New("anilist: rate limited")

// Limiter spaces requests at least gap apart.
type Limiter struct {
	gap time.Duration

	mu   sync.Mutex
	next time.Time // earliest time the next request may go
}

func NewLimiter(gap time.Duration) *Limiter { return &Limiter{gap: gap} }

// Wait blocks until a request may be sent, or ctx ends.
func (l *Limiter) Wait(ctx context.Context) error {
	for {
		l.mu.Lock()
		now := time.Now()
		if !now.Before(l.next) {
			l.next = now.Add(l.gap)
			l.mu.Unlock()
			return nil
		}
		wait := l.next.Sub(now)
		l.mu.Unlock()

		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
	}
}

// Backoff holds every request until retryAfterSeconds from now.
func (l *Limiter) Backoff(retryAfterSeconds int) {
	if retryAfterSeconds <= 0 {
		retryAfterSeconds = 60
	}
	extend := time.Now().Add(time.Duration(retryAfterSeconds) * time.Second)
	l.mu.Lock()
	if extend.After(l.next) {
		l.next = extend
	}
	l.mu.Unlock()
}

var shared = NewLimiter(minGap)

func Wait(ctx context.Context) error { return shared.Wait(ctx) }

func Backoff(retryAfterSeconds int) { shared.Backoff(retryAfterSeconds) }

const (
	enrichWorkers = 2
	enrichQueue   = 256
)

var (
	enrichOnce sync.Once
	enrichJobs chan enrichJob
)

type enrichJob struct {
	timeout time.Duration
	fn      func(context.Context)
}

// Go runs fn in the background; the job is dropped when the queue is full.
func Go(timeout time.Duration, fn func(ctx context.Context)) {
	enrichOnce.Do(func() {
		enrichJobs = make(chan enrichJob, enrichQueue)
		for i := 0; i < enrichWorkers; i++ {
			go func() {
				for j := range enrichJobs {
					ctx, cancel := context.WithTimeout(context.Background(), j.timeout)
					j.fn(ctx)
					cancel()
				}
			}()
		}
	})
	select {
	case enrichJobs <- enrichJob{timeout: timeout, fn: fn}:
	default:
		log.Printf("anilist: background match queue full; skipping one")
	}
}
