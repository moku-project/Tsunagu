package sync

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titles"
)

type Syncer struct {
	db       *sql.DB
	q        *sqlcgen.Queries
	titles   *titles.Store
	cacheDir string
	mediaDir string

	installMu    sync.Mutex
	locks        map[string]*sync.Mutex // one per extension package
	fetches      singleflight.Group
	detailsWake  chan struct{}
	prefetchWake chan struct{}
	// browseAllowed keeps titles the content filter hides out of every listed page stored.
	browseAllowed func(title string, genres []string) bool

	updateMu   sync.Mutex
	updateProg LibraryUpdateProgress
	// updates holds the one update StartLibraryUpdate queued; Running keeps a second out.
	updates chan []int64

	enricher  Enricher
	recompute Recomputer

	onChecked  func(ctx context.Context, mediaID int64, newChapterIDs []int64)
	onFinished func(ctx context.Context)

	preferAPK bool
}

type Enricher interface {
	Enrich(mediaID int64)
}

type Recomputer interface {
	RecomputeMedia(ctx context.Context, mediaID int64) error
}

func (s *Syncer) SetEnricher(e Enricher)     { s.enricher = e }
func (s *Syncer) SetRecomputer(r Recomputer) { s.recompute = r }

func (s *Syncer) SetBrowseFilter(allowed func(title string, genres []string) bool) {
	s.browseAllowed = allowed
}

func (s *Syncer) allowed(title string, genres []string) bool {
	return s.browseAllowed == nil || s.browseAllowed(title, genres)
}

func (s *Syncer) SetPreferAPK(v bool) { s.preferAPK = v }

// SetLibraryUpdateHooks registers callbacks for library update progress.
func (s *Syncer) SetLibraryUpdateHooks(
	onChecked func(ctx context.Context, mediaID int64, newChapterIDs []int64),
	onFinished func(ctx context.Context),
) {
	s.onChecked = onChecked
	s.onFinished = onFinished
}

func New(db *sql.DB, q *sqlcgen.Queries, cacheDir, mediaDir string) *Syncer {
	return &Syncer{db: db, q: q, titles: titles.New(db), cacheDir: cacheDir, mediaDir: mediaDir, locks: make(map[string]*sync.Mutex), detailsWake: make(chan struct{}, 1), prefetchWake: make(chan struct{}, 1), updates: make(chan []int64, 1)}
}

func (s *Syncer) lockFor(packageName string) *sync.Mutex {
	s.installMu.Lock()
	defer s.installMu.Unlock()
	l, ok := s.locks[packageName]
	if !ok {
		l = &sync.Mutex{}
		s.locks[packageName] = l
	}
	return l
}

func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func nonEmpty(s []string) []string {
	out := s[:0:0]
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}

// runShared runs fn once for all concurrent callers of key, waiting at most hydrateWait while it finishes in the background.
func (s *Syncer) runShared(key string, fn func()) {
	done := s.fetches.DoChan(key, func() (any, error) {
		fn()
		return nil, nil
	})
	select {
	case <-done:
	case <-time.After(hydrateWait):
	}
}
