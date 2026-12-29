package ratelimit

import (
	"context"
	"sync"
	"time"
)

// Limiter spaces requests at least gap apart.
type Limiter struct {
	gap time.Duration

	mu   sync.Mutex
	next time.Time // earliest time the next request may go
}

func New(gap time.Duration) *Limiter { return &Limiter{gap: gap} }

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

// AniList is shared by every call to AniList, from matching and tracking alike.
var AniList = New(3 * time.Second)
