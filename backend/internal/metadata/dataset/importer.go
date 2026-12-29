// Package dataset downloads the databases sources publish, matches titles against them, keeps the matches and deletes them.
package dataset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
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
	"tsunagu/backend/internal/metadata"
	"tsunagu/backend/internal/outbound"
)

const (
	// retryAfter is how soon a skipped or failed import tries again.
	retryAfter = 6 * time.Hour
	startDelay = 2 * time.Minute
	// stallAfter is how long a download may go without a byte.
	stallAfter = 30 * time.Second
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

// Importer keeps one source's matches as fresh as its download.
type Importer struct {
	db        *sql.DB
	q         *sqlcgen.Queries
	dir       string
	src       metadata.Source
	settings  Settings
	recompute Recomputer
	client    *http.Client
	wake      chan struct{}
	forced    atomic.Bool

	mu      sync.Mutex
	running bool
	// stop ends the import under way.
	stop context.CancelFunc
}

// New makes an importer for a source with a download, which unpacks it under dir.
func New(conn *sql.DB, dir string, src metadata.Source, s Settings, r Recomputer) *Importer {
	return &Importer{
		db: conn, q: sqlcgen.New(conn), dir: dir, src: src, settings: s, recompute: r,
		client: outbound.NewClient(stallAfter),
		wake:   make(chan struct{}, 1),
	}
}

type Status struct {
	Running     bool
	ImportedAt  time.Time
	AttemptedAt time.Time
	NextRunAt   time.Time
	Every       time.Duration
	Matched     int
	Error       string
	// Skipped means the network or disk check stopped the last attempt, rather than a failure.
	Skipped bool
}

// nextDue is when the next import runs: every after the last one, but never sooner than retryAfter after the last try.
func (s Status) nextDue() time.Time {
	due := s.ImportedAt.Add(s.Every)
	if retry := s.AttemptedAt.Add(retryAfter); retry.After(due) {
		return retry
	}
	return due
}

func (im *Importer) key(name string) string { return metadata.SettingKey(im.src.Key, name) }

func (im *Importer) Status(ctx context.Context) Status {
	im.mu.Lock()
	s := Status{Running: im.running, Every: im.src.Download.Every()}
	im.mu.Unlock()
	if v, err := im.q.GetSetting(ctx, im.key("imported_at")); err == nil {
		s.ImportedAt, _ = time.Parse(time.RFC3339, v)
	}
	if v, err := im.q.GetSetting(ctx, im.key("attempted_at")); err == nil {
		s.AttemptedAt, _ = time.Parse(time.RFC3339, v)
	}
	if v, err := im.q.GetSetting(ctx, im.key("matched")); err == nil {
		s.Matched, _ = strconv.Atoi(v)
	}
	if v, err := im.q.GetSetting(ctx, im.key("error")); err == nil {
		s.Error = v
	}
	if v, err := im.q.GetSetting(ctx, im.key("skipped")); err == nil {
		s.Skipped = v == "1"
	}
	// A download that is overdue runs as soon as the loop gets to it.
	s.NextRunAt = s.nextDue()
	if now := time.Now(); s.NextRunAt.Before(now) {
		s.NextRunAt = now
	}
	return s
}

// Wake makes the loop look again after a setting changed: a source switched off stops its import, and a due one reads as running straight away.
func (im *Importer) Wake(ctx context.Context) {
	if !im.settings.Enabled() {
		im.mu.Lock()
		if im.stop != nil {
			im.stop()
		}
		im.mu.Unlock()
	} else if !time.Now().Before(im.Status(ctx).nextDue()) {
		im.setRunning(true)
	}
	im.signal()
}

// RunNow imports right away, on any connection; someone asked for it. A source switched off never imports.
func (im *Importer) RunNow() {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.running {
		return
	}
	im.running = true
	im.forced.Store(true)
	im.signal()
}

func (im *Importer) signal() {
	select {
	case im.wake <- struct{}{}:
	default:
	}
}

// Run imports whenever the last import has gone stale, until ctx ends.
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
	every := im.src.Download.Every()
	if !im.settings.Enabled() {
		im.setRunning(false)
		return every
	}
	if due := im.Status(ctx).nextDue(); !force && time.Now().Before(due) {
		im.setRunning(false)
		return time.Until(due)
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	im.mu.Lock()
	im.running, im.stop = true, stop
	im.mu.Unlock()
	if !im.settings.Enabled() {
		stop()
	}
	im.save(ctx, "attempted_at", time.Now().UTC().Format(time.RFC3339))
	res, err := im.importOnce(run, force)
	im.mu.Lock()
	im.running, im.stop = false, nil
	im.mu.Unlock()
	if ctx.Err() != nil {
		return 0
	}
	if err != nil && run.Err() != nil {
		log.Printf("%s: switched off; stopped the import", im.src.Key)
		return every
	}
	if err != nil {
		log.Printf("%s: %v", im.src.Key, err)
		im.save(ctx, "error", err.Error())
		skipped := ""
		if errors.Is(err, ErrMetered) || errors.Is(err, ErrSlow) || errors.Is(err, ErrNoSpace) {
			skipped = "1"
		}
		im.save(ctx, "skipped", skipped)
		return retryAfter
	}
	log.Printf("%s: matched %d titles, dropped %d stale matches", im.src.Key, res.Matched, res.Removed)
	im.save(ctx, "imported_at", time.Now().UTC().Format(time.RFC3339))
	im.save(ctx, "matched", strconv.Itoa(res.Matched))
	im.save(ctx, "error", "")
	im.save(ctx, "skipped", "")
	return every
}

func (im *Importer) importOnce(ctx context.Context, force bool) (Result, error) {
	w := watch{metered: !force && !im.settings.AllowMetered(), speed: !force}
	if w.metered && meteredNow() {
		return Result{}, ErrMetered
	}
	f, err := im.src.Download.Latest(ctx, im.client)
	if err != nil {
		return Result{}, err
	}
	if _, free, err := hostinfo.DiskStats(im.dir); err == nil && free < f.Unpacked*5/4 {
		return Result{}, ErrNoSpace
	}
	tmp, err := os.MkdirTemp(im.dir, im.tempPattern())
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(tmp)
	d, err := fetch(ctx, im.client, f, w, func(r io.Reader) (metadata.Dump, error) { return im.src.Download.Unpack(ctx, r, tmp) })
	if err != nil {
		if errors.Is(err, ErrMetered) || errors.Is(err, ErrSlow) {
			return Result{}, err
		}
		return Result{}, fmt.Errorf("download the %s database: %w", im.src.Label, err)
	}
	defer d.Close()
	res, err := Match(ctx, im.db, im.src, d)
	if err != nil {
		return res, fmt.Errorf("match titles: %w", err)
	}
	if res.Matched+res.Removed > 0 {
		if err := im.recompute.RecomputeAll(ctx); err != nil {
			log.Printf("%s: recompute: %v", im.src.Key, err)
		}
	}
	return res, nil
}

func (im *Importer) tempPattern() string { return im.src.Key + "-*" }

// removeLeftovers deletes downloads a crash left behind.
func (im *Importer) removeLeftovers() {
	old, _ := filepath.Glob(filepath.Join(im.dir, im.tempPattern()))
	for _, p := range old {
		os.RemoveAll(p)
	}
}

func (im *Importer) setRunning(v bool) {
	im.mu.Lock()
	im.running = v
	im.mu.Unlock()
}

func (im *Importer) save(ctx context.Context, name, value string) {
	if err := im.q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: im.key(name), Value: value}); err != nil {
		log.Printf("%s: save %s: %v", im.src.Key, name, err)
	}
}
