// Package dataset downloads the databases sources publish, matches titles against them and keeps the matches; the databases too, when asked.
package dataset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	// Enabled and Keep report an error when the setting can't be read, so nothing is deleted on a guess.
	Enabled      func() (bool, error)
	AllowMetered func() bool
	// Keep leaves the database on disk after an import, so titles added later match against it straight away.
	Keep func() (bool, error)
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
	// step, got and size say how far the running import is, for Status.
	step Step
	got  atomic.Int64
	size int64
	// stop ends the import under way.
	stop context.CancelFunc

	keptMu    sync.RWMutex
	kept      *kept
	keptBytes int64
}

// New makes an importer for a source with a download, which unpacks it under dir.
func New(conn *sql.DB, dir string, src metadata.Source, s Settings, r Recomputer) *Importer {
	return &Importer{
		db: conn, q: sqlcgen.New(conn), dir: dir, src: src, settings: s, recompute: r,
		client: outbound.NewClient(stallAfter),
		wake:   make(chan struct{}, 1),
	}
}

// Step is what a running import is doing.
type Step string

const (
	StepDownload Step = "download"
	StepMatch    Step = "match"
	StepKeep     Step = "keep"
)

type Status struct {
	Running bool
	Step    Step
	// Progress is how much of the download has arrived, from 0 to 1, while Step is StepDownload.
	Progress    float64
	ImportedAt  time.Time
	AttemptedAt time.Time
	NextRunAt   time.Time
	Every       time.Duration
	Matched     int
	Error       string
	// Skipped means the network or disk check stopped the last attempt, rather than a failure.
	Skipped bool
	// Keep asks for the database to stay on disk; Kept says it's there.
	Keep bool
	Kept bool
	// Size is the bytes the kept copy takes, or the last download took; 0 before the first.
	Size int64
}

// nextDue is when the next import runs: every after the last one, but never sooner than retryAfter after the last try.
func (s Status) nextDue() time.Time {
	due := s.ImportedAt.Add(s.Every)
	if retry := s.AttemptedAt.Add(retryAfter); retry.After(due) {
		return retry
	}
	return due
}

// due is when the next import runs; one asked to keep the database and holding none runs as soon as it may try again.
func (im *Importer) due(s Status) time.Time {
	if im.keeps() && !im.holding() {
		return s.AttemptedAt.Add(retryAfter)
	}
	return s.nextDue()
}

func (im *Importer) key(name string) string { return metadata.SettingKey(im.src.Key, name) }

func (im *Importer) Status(ctx context.Context) Status {
	im.mu.Lock()
	s := Status{Running: im.running, Every: im.src.Download.Every()}
	if im.running {
		s.Step = im.step
		if im.step == StepDownload && im.size > 0 {
			s.Progress = min(1, float64(im.got.Load())/float64(im.size))
		}
	}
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
	s.Keep = im.keeps()
	im.keptMu.RLock()
	s.Kept, s.Size = im.kept != nil, im.keptBytes
	im.keptMu.RUnlock()
	if v, err := im.q.GetSetting(ctx, im.key("size")); err == nil && !s.Kept {
		s.Size, _ = strconv.ParseInt(v, 10, 64)
	}
	// A download that is overdue runs as soon as the loop gets to it.
	s.NextRunAt = im.due(s)
	if now := time.Now(); s.NextRunAt.Before(now) {
		s.NextRunAt = now
	}
	return s
}

// Wake makes the loop look again after a setting changed: a source switched off stops its import, and a due one reads as running straight away.
func (im *Importer) Wake(ctx context.Context) {
	if !im.enabled() {
		im.mu.Lock()
		if im.stop != nil {
			im.stop()
		}
		im.mu.Unlock()
	} else if !time.Now().Before(im.due(im.Status(ctx))) {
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
	im.settleKept(ctx)
	defer im.closeKept()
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
	im.settleKept(ctx)
	if !im.enabled() {
		im.setRunning(false)
		return every
	}
	if due := im.due(im.Status(ctx)); !force && time.Now().Before(due) {
		im.setRunning(false)
		return time.Until(due)
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	im.mu.Lock()
	im.running, im.stop = true, stop
	im.mu.Unlock()
	if !im.enabled() {
		stop()
	}
	im.save(ctx, "attempted_at", time.Now().UTC().Format(time.RFC3339))
	res, err := im.importOnce(run, force)
	im.mu.Lock()
	im.running, im.stop, im.step = false, nil, ""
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
		if errors.Is(err, errMetered) || errors.Is(err, errSlow) || errors.Is(err, errNoSpace) {
			skipped = "1"
		}
		im.save(ctx, "skipped", skipped)
		return retryAfter
	}
	log.Printf("%s: %d titles matched, %d of them changed, %d stale matches dropped", im.src.Key, res.Held, res.Matched, res.Removed)
	im.save(ctx, "imported_at", time.Now().UTC().Format(time.RFC3339))
	im.save(ctx, "matched", strconv.Itoa(res.Held))
	im.save(ctx, "error", "")
	im.save(ctx, "skipped", "")
	return every
}

func (im *Importer) importOnce(ctx context.Context, force bool) (Result, error) {
	w := watch{metered: !force && !im.settings.AllowMetered(), speed: !force}
	if w.metered && meteredNow() {
		return Result{}, errMetered
	}
	im.setStep(StepDownload, 0)
	f, err := im.src.Download.Latest(ctx, im.client)
	if err != nil {
		return Result{}, err
	}
	im.setStep(StepDownload, f.Size)
	if _, free, err := hostinfo.DiskStats(im.dir); err == nil && free < f.Unpacked*5/4 {
		return Result{}, errNoSpace
	}
	tmp, err := os.MkdirTemp(im.dir, im.tempPattern())
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(tmp)
	d, err := fetch(ctx, im.client, f, w, &im.got, func(r io.Reader) (metadata.Dump, error) { return im.src.Download.Unpack(ctx, r, tmp) })
	if err != nil {
		if errors.Is(err, errMetered) || errors.Is(err, errSlow) {
			return Result{}, err
		}
		return Result{}, fmt.Errorf("download the %s database: %w", im.src.Label, err)
	}
	im.setStep(StepMatch, 0)
	res, err := Match(ctx, im.db, im.src, d)
	keep := err == nil && im.keeps()
	if keep {
		im.setStep(StepKeep, 0)
		if err := buildIndex(ctx, d, tmp); err != nil {
			log.Printf("%s: index the database to keep: %v", im.src.Key, err)
			keep = false
		}
	}
	d.Close()
	// Batches committed before a failure changed titles too.
	if res.Matched+res.Removed > 0 {
		if err := im.recompute.RecomputeAll(ctx); err != nil {
			log.Printf("%s: recompute: %v", im.src.Key, err)
		}
	}
	if err != nil {
		return res, fmt.Errorf("match titles: %w", err)
	}
	im.save(ctx, "size", strconv.FormatInt(dirSize(tmp), 10))
	if keep {
		im.adopt(ctx, tmp)
	}
	return res, nil
}

func (im *Importer) setStep(s Step, size int64) {
	im.mu.Lock()
	defer im.mu.Unlock()
	im.step, im.size = s, size
	im.got.Store(0)
}

func (im *Importer) tempPattern() string { return im.src.Key + "-*" }

// removeLeftovers deletes downloads a crash left behind.
func (im *Importer) removeLeftovers() {
	old, _ := filepath.Glob(filepath.Join(im.dir, im.tempPattern()))
	for _, p := range old {
		os.RemoveAll(p)
	}
}

// MatchTitles matches titles with no match yet against the kept database, if there is one.
func (im *Importer) MatchTitles(ctx context.Context, ids []int64) []int64 {
	im.keptMu.RLock()
	defer im.keptMu.RUnlock()
	if im.kept == nil {
		return nil
	}
	res, err := im.kept.match(ctx, im.db, im.src, ids)
	if err != nil {
		log.Printf("%s: match %d titles against the kept database: %v", im.src.Key, len(ids), err)
	}
	return res.matched
}

func (im *Importer) enabled() bool {
	on, err := im.settings.Enabled()
	return err == nil && on
}

func (im *Importer) keeps() bool {
	on, err := im.settings.Keep()
	return err == nil && on
}

const keptSuffix = ".kept"

func (im *Importer) keptDir() string { return filepath.Join(im.dir, im.src.Key+keptSuffix) }

// RemoveRetired deletes the kept databases in dir of sources no longer offered.
func RemoveRetired(dir string, offered map[string]*Importer) {
	kept, _ := filepath.Glob(filepath.Join(dir, "*"+keptSuffix))
	for _, p := range kept {
		if _, ok := offered[strings.TrimSuffix(filepath.Base(p), keptSuffix)]; ok {
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			log.Printf("metadata: removing %s, kept for a source no longer offered: %v", p, err)
		}
	}
}

func (im *Importer) holding() bool {
	im.keptMu.RLock()
	defer im.keptMu.RUnlock()
	return im.kept != nil
}

// settleKept opens the kept database while it should be kept, and deletes it once it shouldn't.
func (im *Importer) settleKept(ctx context.Context) {
	im.keptMu.Lock()
	defer im.keptMu.Unlock()
	on, err := im.settings.Enabled()
	keep, kerr := im.settings.Keep()
	if err = errors.Join(err, kerr); err != nil {
		log.Printf("%s: read whether to keep the database: %v", im.src.Key, err)
		return
	}
	if !on || !keep {
		im.dropLocked()
		return
	}
	if im.kept != nil {
		return
	}
	k, rebuilt, err := openKept(ctx, im.src.Download, im.keptDir())
	switch {
	case err == nil:
		im.kept, im.keptBytes = k, dirSize(im.keptDir())
		if rebuilt {
			im.matchUnmatched(ctx)
		}
	case !errors.Is(err, fs.ErrNotExist):
		log.Printf("%s: open the kept database: %v", im.src.Key, err)
		im.dropLocked()
	}
}

// adopt keeps a freshly imported database in place of the last one.
func (im *Importer) adopt(ctx context.Context, tmp string) {
	im.keptMu.Lock()
	defer im.keptMu.Unlock()
	im.dropLocked()
	dir := im.keptDir()
	if err := os.Rename(tmp, dir); err != nil {
		log.Printf("%s: keep the database: %v", im.src.Key, err)
		return
	}
	k, _, err := openKept(ctx, im.src.Download, dir)
	if err != nil {
		log.Printf("%s: open the kept database: %v", im.src.Key, err)
		im.dropLocked()
		return
	}
	im.kept, im.keptBytes = k, dirSize(dir)
}

// matchUnmatched matches every title with no match yet, once an index rebuilt with new name keys may find more of them.
func (im *Importer) matchUnmatched(ctx context.Context) {
	res, err := im.kept.match(ctx, im.db, im.src, nil)
	if err != nil {
		log.Printf("%s: match titles against the rebuilt index: %v", im.src.Key, err)
	}
	if res.Matched > 0 {
		log.Printf("%s: matched %d more titles against the rebuilt index", im.src.Key, res.Matched)
		if err := im.recompute.RecomputeAll(ctx); err != nil {
			log.Printf("%s: recompute: %v", im.src.Key, err)
		}
	}
}

func (im *Importer) dropLocked() {
	if im.kept != nil {
		im.kept.Close()
		im.kept, im.keptBytes = nil, 0
	}
	if err := os.RemoveAll(im.keptDir()); err != nil {
		log.Printf("%s: delete the kept database: %v", im.src.Key, err)
	}
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if info, err := e.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

func (im *Importer) closeKept() {
	im.keptMu.Lock()
	defer im.keptMu.Unlock()
	if im.kept != nil {
		im.kept.Close()
		im.kept = nil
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
