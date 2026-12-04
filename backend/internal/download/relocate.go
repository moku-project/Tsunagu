package download

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/fsmove"
	"tsunagu/backend/internal/localsource"
)

type RelocateResult struct {
	MovedFiles int64
	MovedBytes int64
	NewPath    string
}

// RelocatePhase is the step a downloads move is on.
type RelocatePhase string

const (
	PhasePreparing RelocatePhase = "preparing" // waiting for running downloads to stop
	PhaseCopying   RelocatePhase = "copying"
	PhaseUpdating  RelocatePhase = "updating" // rewriting database paths
	PhaseCleaning  RelocatePhase = "cleaning" // deleting the old copies
)

// RelocateProgress reports a downloads move as it runs.
type RelocateProgress struct {
	Phase      RelocatePhase
	TotalFiles int64
	TotalBytes int64
	MovedFiles int64
	MovedBytes int64
}

// RelocateOptions configures a downloads move.
type RelocateOptions struct {
	// Migrate copies the existing downloads over; otherwise only the folder
	// for new downloads changes.
	Migrate bool
	// Progress, when set, is called as the move advances.
	Progress func(RelocateProgress)
	// Commit, when set, runs once the files and database point at the new
	// folder and before downloads resume, so the caller can switch the
	// configured folder while nothing is downloading.
	Commit func(newPath string) error
}

var downloadSubdirs = []string{"manga", "anime", "novels"}

// SetDB gives the manager the database handle it needs for transactions.
func (m *Manager) SetDB(db *sql.DB) { m.db = db }

// Relocate moves the downloads folder to newPath.
//
// With Migrate, downloading stops for the whole move: running jobs are
// interrupted and requeued, no new ones start, and they all resume at the
// end. Otherwise a chapter finishing mid-move would land in the old folder
// after it had been copied, and be deleted with it. Database paths are
// rewritten in one transaction, and only files whose copy was checked are
// deleted from the old folder.
func (m *Manager) Relocate(ctx context.Context, newPath string, opts RelocateOptions) (RelocateResult, error) {
	trimmed := strings.TrimSpace(newPath)
	if trimmed == "" {
		trimmed = m.mediaDir
	}
	newAbs, err := filepath.Abs(trimmed)
	if err != nil {
		return RelocateResult{}, fmt.Errorf("resolve path: %w", err)
	}
	cur := filepath.Clean(m.DownloadsDir())
	// Compared on disk: the same folder reached through a symlink or another
	// spelling must not be copied onto itself and then deleted.
	rel, err := fsmove.Relate(cur, newAbs)
	if err != nil {
		return RelocateResult{}, fmt.Errorf("compare paths: %w", err)
	}
	switch rel {
	case fsmove.Same:
		return RelocateResult{NewPath: newAbs}, commit(opts, newAbs)
	case fsmove.Nested:
		return RelocateResult{}, fmt.Errorf("new downloads path must not be nested inside the current one")
	}
	if err := os.MkdirAll(newAbs, 0o755); err != nil {
		return RelocateResult{}, fmt.Errorf("create %s: %w", newAbs, err)
	}
	probe := filepath.Join(newAbs, ".tsunagu-write-test")
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return RelocateResult{}, fmt.Errorf("path not writable: %w", err)
	}
	_ = os.Remove(probe)

	res := RelocateResult{NewPath: newAbs}
	if !opts.Migrate {
		return res, commit(opts, newAbs)
	}

	report := func(p RelocateProgress) {
		if opts.Progress != nil {
			opts.Progress(p)
		}
	}
	report(RelocateProgress{Phase: PhasePreparing})
	resume := m.holdForMove()
	defer resume()

	var prog RelocateProgress
	for _, sub := range downloadSubdirs {
		f, b := treeSize(filepath.Join(cur, sub))
		prog.TotalFiles += f
		prog.TotalBytes += b
	}
	prog.Phase = PhaseCopying
	report(prog)

	copied := map[string][]string{}
	for _, sub := range downloadSubdirs {
		src := filepath.Join(cur, sub)
		if info, statErr := os.Stat(src); statErr != nil || !info.IsDir() {
			continue
		}
		baseFiles, baseBytes := prog.MovedFiles, prog.MovedBytes
		c, cpErr := fsmove.CopyTree(ctx, src, filepath.Join(newAbs, sub), func(files, bytes int64) {
			prog.MovedFiles, prog.MovedBytes = baseFiles+files, baseBytes+bytes
			report(prog)
		})
		copied[sub] = c.Files
		prog.MovedFiles, prog.MovedBytes = baseFiles+int64(len(c.Files)), baseBytes+c.Bytes
		res.MovedFiles, res.MovedBytes = prog.MovedFiles, prog.MovedBytes
		if cpErr != nil {
			// The database still points at the old folder, which is intact.
			return res, fmt.Errorf("copy %s: %w", sub, cpErr)
		}
	}

	prog.Phase = PhaseUpdating
	report(prog)
	if err := m.rewritePathsTx(ctx, cur, newAbs); err != nil {
		return res, fmt.Errorf("rewrite database paths: %w", err)
	}
	if err := commit(opts, newAbs); err != nil {
		return res, err
	}

	prog.Phase = PhaseCleaning
	report(prog)
	for _, sub := range downloadSubdirs {
		if err := fsmove.RemoveCopied(filepath.Join(cur, sub), copied[sub]); err != nil {
			log.Printf("download: relocate: removing old files under %s: %v", sub, err)
		}
	}
	return res, nil
}

func commit(opts RelocateOptions, newPath string) error {
	if opts.Commit == nil {
		return nil
	}
	return opts.Commit(newPath)
}

func treeSize(root string) (files, bytes int64) {
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				files++
				bytes += info.Size()
			}
		}
		return nil
	})
	return files, bytes
}

// holdForMove stops all downloading until the returned func is called:
// running jobs are interrupted (and requeued, not failed), and no job starts
// until then.
func (m *Manager) holdForMove() (resume func()) {
	m.runningMu.Lock()
	m.moving = true
	for _, run := range m.running {
		run.requeue = true
		run.cancel()
	}
	m.runningMu.Unlock()
	// Waits for every worker to leave processOne; a worker that arrives
	// later sees moving and backs off.
	m.moveMu.Lock()
	return func() {
		// Interrupted jobs go back to the queue in their old order.
		if err := m.q.RequeueOrphanedDownloads(context.Background()); err != nil {
			log.Printf("download: requeueing jobs interrupted by the move: %v", err)
		}
		m.runningMu.Lock()
		m.moving = false
		m.runningMu.Unlock()
		m.moveMu.Unlock()
		m.Wake()
	}
}

func isSubpath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// rewritePathsTx rewrites every downloaded file's path from oldRoot to
// newRoot in one transaction, so a failure leaves them all pointing at the
// old folder rather than half at each.
func (m *Manager) rewritePathsTx(ctx context.Context, oldRoot, newRoot string) error {
	if m.db == nil {
		return m.rewritePaths(ctx, m.q, oldRoot, newRoot)
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := m.rewritePaths(ctx, m.q.WithTx(tx), oldRoot, newRoot); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (m *Manager) rewritePaths(ctx context.Context, q *sqlcgen.Queries, oldRoot, newRoot string) error {
	remap := func(p string) (string, bool) {
		clean := filepath.Clean(p)
		for _, sub := range downloadSubdirs {
			base := filepath.Join(oldRoot, sub)
			if clean == base || strings.HasPrefix(clean, base+string(filepath.Separator)) {
				rel, err := filepath.Rel(oldRoot, clean)
				if err != nil {
					return "", false
				}
				return filepath.Join(newRoot, rel), true
			}
		}
		return "", false
	}

	pages, err := q.ListAllMangaPagePaths(ctx)
	if err != nil {
		return err
	}
	for _, r := range pages {
		lp := r.LocalPath.String
		if archivePath, entryName, ok := localsource.ParseZipPagePath(lp); ok {
			np, ok := remap(archivePath)
			if !ok {
				continue
			}
			if err := q.SetMangaPagePath(ctx, sqlcgen.SetMangaPagePathParams{
				LocalPath:  sql.NullString{String: localsource.ZipPagePath(np, entryName), Valid: true},
				ChapterID:  r.ChapterID,
				PageNumber: r.PageNumber,
			}); err != nil {
				return err
			}
			continue
		}
		np, ok := remap(lp)
		if !ok {
			continue
		}
		if err := q.SetMangaPagePath(ctx, sqlcgen.SetMangaPagePathParams{
			LocalPath:  sql.NullString{String: np, Valid: true},
			ChapterID:  r.ChapterID,
			PageNumber: r.PageNumber,
		}); err != nil {
			return err
		}
	}

	novels, err := q.ListAllNovelContentPaths(ctx)
	if err != nil {
		return err
	}
	for _, r := range novels {
		np, ok := remap(r.LocalPath.String)
		if !ok {
			continue
		}
		if err := q.SetNovelChapterContentPath(ctx, sqlcgen.SetNovelChapterContentPathParams{
			LocalPath: sql.NullString{String: np, Valid: true},
			ChapterID: r.ChapterID,
		}); err != nil {
			return err
		}
	}

	streams, err := q.ListAllEpisodeStreamPaths(ctx)
	if err != nil {
		return err
	}
	for _, r := range streams {
		np, ok := remap(r.LocalPath.String)
		if !ok {
			continue
		}
		if err := q.SetAnimeEpisodeStreamPath(ctx, sqlcgen.SetAnimeEpisodeStreamPathParams{
			LocalPath: sql.NullString{String: np, Valid: true},
			ChapterID: r.ChapterID,
		}); err != nil {
			return err
		}
	}
	return nil
}
