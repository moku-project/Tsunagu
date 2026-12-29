// Package mangabaka downloads the MangaBaka database, matches titles against it, keeps the matches and deletes it.
package mangabaka

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/hostinfo"
	"tsunagu/backend/internal/outbound"
)

const (
	// Interval is how long an import stays fresh; tags change slowly.
	Interval = 30 * 24 * time.Hour
	// retryAfter is how soon a skipped or failed import tries again.
	retryAfter = 6 * time.Hour
	startDelay = 2 * time.Minute
	// stallAfter is how long the download may go without a byte.
	stallAfter = 30 * time.Second
	// The unpacked database is about three times the archive; the rest is headroom.
	spaceFactor = 4

	keyImportedAt  = "mangabaka.imported_at"
	keyAttemptedAt = "mangabaka.attempted_at"
	keyMatched     = "mangabaka.matched"
	keyError       = "mangabaka.error"
	keySkipped     = "mangabaka.skipped"
	tempPattern    = "mangabaka-*"
)

// Recomputer re-ranks titles once their tags change.
type Recomputer interface {
	RecomputeAll(ctx context.Context) error
}

// Settings are read on every pass, so changes apply without a restart.
type Settings struct {
	Enabled      func() bool
	AllowMetered func() bool
}

type Importer struct {
	db        *sql.DB
	q         *sqlcgen.Queries
	dir       string
	settings  Settings
	recompute Recomputer
	client    *http.Client
	wake      chan struct{}
	forced    atomic.Bool

	mu      sync.Mutex
	running bool
}

// New makes an importer that unpacks the dump under dir.
func New(conn *sql.DB, dir string, s Settings, r Recomputer) *Importer {
	return &Importer{
		db: conn, q: sqlcgen.New(conn), dir: dir, settings: s, recompute: r,
		client: outbound.NewClient(stallAfter),
		wake:   make(chan struct{}, 1),
	}
}

type Status struct {
	Enabled     bool
	Running     bool
	ImportedAt  time.Time
	AttemptedAt time.Time
	NextRunAt   time.Time
	Matched     int
	Error       string
	// Skipped means the network or disk check stopped the last attempt, rather than a failure.
	Skipped bool
}

// nextDue is when the next import runs: Interval after the last one, but never sooner than retryAfter after the last try.
func (s Status) nextDue() time.Time {
	due := s.ImportedAt.Add(Interval)
	if retry := s.AttemptedAt.Add(retryAfter); retry.After(due) {
		return retry
	}
	return due
}

func (im *Importer) Status(ctx context.Context) Status {
	im.mu.Lock()
	running := im.running
	im.mu.Unlock()
	s := Status{Enabled: im.settings.Enabled(), Running: running}
	if v, err := im.q.GetSetting(ctx, keyImportedAt); err == nil {
		s.ImportedAt, _ = time.Parse(time.RFC3339, v)
	}
	if v, err := im.q.GetSetting(ctx, keyAttemptedAt); err == nil {
		s.AttemptedAt, _ = time.Parse(time.RFC3339, v)
	}
	if v, err := im.q.GetSetting(ctx, keyMatched); err == nil {
		s.Matched, _ = strconv.Atoi(v)
	}
	if v, err := im.q.GetSetting(ctx, keyError); err == nil {
		s.Error = v
	}
	if v, err := im.q.GetSetting(ctx, keySkipped); err == nil {
		s.Skipped = v == "1"
	}
	// A download that is overdue runs as soon as the loop gets to it.
	s.NextRunAt = s.nextDue()
	if now := time.Now(); s.NextRunAt.Before(now) {
		s.NextRunAt = now
	}
	return s
}

// Wake makes the loop look again, after a setting changed.
func (im *Importer) Wake() { im.signal() }

// RunNow imports right away, on any connection; someone asked for it.
func (im *Importer) RunNow() {
	im.forced.Store(true)
	im.setRunning(true)
	im.signal()
}

func (im *Importer) signal() {
	select {
	case im.wake <- struct{}{}:
	default:
	}
}

// Run imports whenever the last import is older than Interval, until ctx ends.
func (im *Importer) Run(ctx context.Context) {
	im.removeLeftovers()
	select {
	case <-ctx.Done():
		return
	case <-time.After(startDelay):
	case <-im.wake:
	}
	for {
		t := time.NewTimer(im.pass(ctx, im.forced.Swap(false)))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-im.wake:
			t.Stop()
		}
	}
}

// pass imports if one is due or forced, and says how long until the next look.
func (im *Importer) pass(ctx context.Context, force bool) time.Duration {
	if !force {
		if !im.settings.Enabled() {
			return Interval
		}
		if due := im.Status(ctx).nextDue(); time.Now().Before(due) {
			return time.Until(due)
		}
	}
	im.setRunning(true)
	im.save(ctx, keyAttemptedAt, time.Now().UTC().Format(time.RFC3339))
	res, err := im.importOnce(ctx, force)
	im.setRunning(false)
	if ctx.Err() != nil {
		return 0
	}
	if err != nil {
		log.Printf("mangabaka: %v", err)
		im.save(ctx, keyError, err.Error())
		skipped := ""
		if errors.Is(err, ErrMetered) || errors.Is(err, ErrSlow) || errors.Is(err, ErrNoSpace) {
			skipped = "1"
		}
		im.save(ctx, keySkipped, skipped)
		return retryAfter
	}
	log.Printf("mangabaka: matched %d titles, dropped %d stale matches", res.Matched, res.Removed)
	im.save(ctx, keyImportedAt, time.Now().UTC().Format(time.RFC3339))
	im.save(ctx, keyMatched, strconv.Itoa(res.Matched))
	im.save(ctx, keyError, "")
	im.save(ctx, keySkipped, "")
	return Interval
}

func (im *Importer) importOnce(ctx context.Context, force bool) (Result, error) {
	w := watch{metered: !force && !im.settings.AllowMetered(), speed: !force}
	if w.metered && meteredNow() {
		return Result{}, ErrMetered
	}
	f, err := latestDump(ctx, im.client)
	if err != nil {
		return Result{}, err
	}
	if _, free, err := hostinfo.DiskStats(im.dir); err == nil && free < f.size*spaceFactor {
		return Result{}, ErrNoSpace
	}
	tmp, err := os.MkdirTemp(im.dir, tempPattern)
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(tmp)
	dest := filepath.Join(tmp, "series.sqlite")
	if err := download(ctx, im.client, f, dest, w); err != nil {
		if errors.Is(err, ErrMetered) || errors.Is(err, ErrSlow) {
			return Result{}, err
		}
		return Result{}, fmt.Errorf("download the MangaBaka dump: %w", err)
	}
	res, err := match(ctx, im.db, dest)
	if err != nil {
		return res, fmt.Errorf("match titles: %w", err)
	}
	if im.recompute != nil && res.Matched+res.Removed > 0 {
		if err := im.recompute.RecomputeAll(ctx); err != nil {
			log.Printf("mangabaka: recompute: %v", err)
		}
	}
	return res, nil
}

// removeLeftovers deletes dumps a crash left behind.
func (im *Importer) removeLeftovers() {
	old, _ := filepath.Glob(filepath.Join(im.dir, tempPattern))
	for _, p := range old {
		os.RemoveAll(p)
	}
}

func (im *Importer) setRunning(v bool) {
	im.mu.Lock()
	im.running = v
	im.mu.Unlock()
}

func (im *Importer) save(ctx context.Context, key, value string) {
	if err := im.q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: key, Value: value}); err != nil {
		log.Printf("mangabaka: save %s: %v", key, err)
	}
}
