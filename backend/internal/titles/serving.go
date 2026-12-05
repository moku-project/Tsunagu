package titles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"tsunagu/backend/internal/db/sqlcgen"
)

// Fetch is how to fetch one chapter: the chapter's own ID and naming, and the source entry and chapter
// to ask for it.
type Fetch = sqlcgen.GetChapterDownloadContextRow

// ErrNoSource means no source of the chapter's title can be asked for it.
var ErrNoSource = errors.New("no installed source has this chapter")

// Serving decides where a chapter is fetched from. Its own source, normally. When that can't serve it,
// the same chapter on the title's other sources, in their order; the chapter then keeps coming from the
// source that worked for a while, so its pages don't mix sources mid-read.
type Serving struct {
	q        *sqlcgen.Queries
	mu       sync.Mutex
	fallback map[int64]served // chapters being served by another source than their own
}

type served struct {
	fetch Fetch
	at    time.Time
}

const (
	// servedFor is how long a chapter keeps coming from the source that served it instead of its own.
	servedFor = 30 * time.Minute
	// maxFallbacks bounds what Serving remembers; past it, it starts over.
	maxFallbacks = 1024
)

func NewServing(q *sqlcgen.Queries) *Serving {
	return &Serving{q: q, fallback: map[int64]served{}}
}

func (s *Serving) remembered(chapterID int64) (Fetch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.fallback[chapterID]
	if ok && time.Since(f.at) > servedFor {
		delete(s.fallback, chapterID)
		return Fetch{}, false
	}
	return f.fetch, ok
}

func (s *Serving) remember(chapterID int64, f Fetch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, e := range s.fallback {
		if now.Sub(e.at) > servedFor {
			delete(s.fallback, id)
		}
	}
	if len(s.fallback) >= maxFallbacks {
		s.fallback = map[int64]served{}
	}
	s.fallback[chapterID] = served{fetch: f, at: now}
}

func (s *Serving) forget(chapterID int64) {
	s.mu.Lock()
	delete(s.fallback, chapterID)
	s.mu.Unlock()
}

// own is how to fetch a chapter from its own source; ok is false when that source has no extension.
func (s *Serving) own(ctx context.Context, chapterID int64) (Fetch, bool, error) {
	f, err := s.q.GetChapterDownloadContext(ctx, chapterID)
	if errors.Is(err, sql.ErrNoRows) {
		return f, false, nil
	}
	return f, err == nil, err
}

// alternates lists the same chapter on the title's other sources, best first, each kept under the
// chapter's own identity and naming so what is fetched lands where the chapter's would.
func (s *Serving) alternates(ctx context.Context, chapterID int64, own Fetch, haveOwn bool) ([]Fetch, error) {
	rows, err := s.q.ListChapterAlternates(ctx, chapterID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	if !haveOwn {
		ch, err := s.q.GetChapter(ctx, chapterID)
		if err != nil {
			return nil, err
		}
		own = Fetch{ChapterID: ch.ID, ChapterTitle: ch.Title, ChapterNumber: ch.Number}
	}
	out := make([]Fetch, 0, len(rows))
	for _, alt := range rows {
		f, err := s.q.GetChapterDownloadContext(ctx, alt.ID)
		if err != nil {
			continue
		}
		g := own
		g.SourceEntryID, g.SourceChapterID, g.ExtensionPackageName = f.SourceEntryID, f.SourceChapterID, f.ExtensionPackageName
		if !haveOwn {
			g.LibraryTitle, g.ContentType, g.NameClash = f.LibraryTitle, f.ContentType, f.NameClash
		}
		out = append(out, g)
	}
	return out, nil
}

// Candidates lists every way to fetch a chapter, best first: the source serving it if that isn't its
// own, its own source, then the same chapter on the title's other sources.
func (s *Serving) Candidates(ctx context.Context, chapterID int64) ([]Fetch, error) {
	own, haveOwn, err := s.own(ctx, chapterID)
	if err != nil {
		return nil, err
	}
	var out []Fetch
	if f, ok := s.remembered(chapterID); ok {
		out = append(out, f)
	}
	if haveOwn {
		out = append(out, own)
	}
	alts, err := s.alternates(ctx, chapterID, own, haveOwn)
	if err != nil {
		return nil, err
	}
	out = append(out, alts...)
	if len(out) == 0 {
		return nil, fmt.Errorf("chapter %d: %w", chapterID, ErrNoSource)
	}
	return out, nil
}

// Current is how a chapter is being fetched now: the source serving it instead of its own, else its own.
func (s *Serving) Current(ctx context.Context, chapterID int64) (Fetch, error) {
	if f, ok := s.remembered(chapterID); ok {
		return f, nil
	}
	c, err := s.Candidates(ctx, chapterID)
	if err != nil {
		return Fetch{}, err
	}
	return c[0], nil
}

// Worked records the way a chapter was fetched, for a caller that went through Candidates itself.
func (s *Serving) Worked(chapterID int64, f Fetch) {
	if own, ok, err := s.own(context.Background(), chapterID); err == nil && ok && own == f {
		s.forget(chapterID)
		return
	}
	s.remember(chapterID, f)
}

// Try fetches a chapter with fn: from the source serving it, its own source, or failing those the same
// chapter on the title's other sources. The other sources are only looked up when needed.
func Try[T any](ctx context.Context, s *Serving, chapterID int64, fn func(Fetch) (T, error)) (T, Fetch, error) {
	var zero T
	var firstErr error
	if f, ok := s.remembered(chapterID); ok {
		if v, err := fn(f); err == nil {
			return v, f, nil
		} else if ctx.Err() != nil {
			return zero, f, ctx.Err()
		}
		s.forget(chapterID)
	}
	own, haveOwn, err := s.own(ctx, chapterID)
	if err != nil {
		return zero, Fetch{}, err
	}
	if haveOwn {
		v, err := fn(own)
		if err == nil {
			return v, own, nil
		}
		if ctx.Err() != nil {
			return zero, own, ctx.Err()
		}
		firstErr = err
	}
	alts, err := s.alternates(ctx, chapterID, own, haveOwn)
	if err != nil {
		return zero, own, err
	}
	for _, f := range alts {
		v, err := fn(f)
		if err == nil {
			s.remember(chapterID, f)
			return v, f, nil
		}
		if ctx.Err() != nil {
			return zero, f, ctx.Err()
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("chapter %d: %w", chapterID, ErrNoSource)
	}
	return zero, own, firstErr
}
