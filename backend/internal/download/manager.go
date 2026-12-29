package download

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/sandbox"
	"tsunagu/backend/internal/titles"
)

type Manager struct {
	q *sqlcgen.Queries
	// sv picks which of a title's sources a chapter is downloaded from.
	sv       *titles.Serving
	db       *sql.DB // for transactions; see SetDB
	sc       *sandbox.SupervisedClient
	mediaDir string

	dirMu        sync.RWMutex
	downloadsDir string

	formatMu    sync.RWMutex
	imageFormat string

	pollInterval time.Duration
	workers      int

	wakeCh    chan struct{}
	baseCtx   context.Context // cancelled by Shutdown, ending running jobs
	stopJobs  context.CancelFunc
	stopCh    chan struct{}
	wg        sync.WaitGroup
	runningMu sync.Mutex
	running   map[int64]*runningJob
	moving    bool         // a downloads move holds the queue; guarded by runningMu
	moveMu    sync.RWMutex // held shared by each processOne, exclusively by a move

	pausedMu sync.RWMutex
	paused   bool

	videoEngine VideoDownloadEngine // nil: episodes are downloaded with ffmpeg
}

func New(q *sqlcgen.Queries, sc *sandbox.SupervisedClient, mediaDir, downloadsDir, imageFormat string) *Manager {
	if strings.TrimSpace(downloadsDir) == "" {
		downloadsDir = mediaDir
	}
	if imageFormat != "cbz" {
		imageFormat = "loose"
	}
	baseCtx, stopJobs := context.WithCancel(context.Background())
	return &Manager{
		baseCtx:      baseCtx,
		stopJobs:     stopJobs,
		q:            q,
		sc:           sc,
		mediaDir:     mediaDir,
		downloadsDir: downloadsDir,
		imageFormat:  imageFormat,
		pollInterval: 30 * time.Second,
		workers:      2,
		wakeCh:       make(chan struct{}, 1),
		stopCh:       make(chan struct{}),
		running:      make(map[int64]*runningJob),
	}
}

func (m *Manager) Start() {
	if err := m.q.RequeueOrphanedDownloads(context.Background()); err != nil {
		log.Printf("download: requeue orphaned jobs failed: %v", err)
	}

	for i := 0; i < m.workers; i++ {
		m.wg.Add(1)
		go m.workerLoop()
	}
}

func (m *Manager) Shutdown() {
	close(m.stopCh)
	m.stopJobs()
	m.wg.Wait()
}

func (m *Manager) Wake() {
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

func (m *Manager) workerLoop() {
	defer m.wg.Done()
	// Everything that queues a job calls Wake; the tick only backs that up.
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()
	for {
		m.drain()
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
		case <-m.wakeCh:
		}
	}
}

func (m *Manager) drain() {
	for !m.IsPaused() {
		select {
		case <-m.stopCh:
			return
		default:
		}
		if !m.processOne() {
			return
		}
	}
}

// processOne runs the next queued job, if any, and reports whether it took one.
func (m *Manager) processOne() bool {
	m.moveMu.RLock()
	defer m.moveMu.RUnlock()
	m.runningMu.Lock()
	moving := m.moving
	m.runningMu.Unlock()
	if moving {
		return false
	}

	job, err := m.q.ClaimNextQueuedDownload(context.Background())
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("download: claiming the next job failed: %v", err)
		}
		return false
	}
	// More may be queued, so an idle worker should look too.
	m.Wake()
	m.run(job)
	return true
}

func (m *Manager) run(job sqlcgen.Download) {
	ctx := context.Background()
	jobCtx, cancel := context.WithCancel(m.baseCtx)
	run := &runningJob{cancel: cancel, done: make(chan struct{})}
	m.runningMu.Lock()
	m.running[job.ChapterID] = run
	if m.moving { // a move began after the check above
		run.requeue = true
		cancel()
	}
	requeue := func() bool {
		m.runningMu.Lock()
		defer m.runningMu.Unlock()
		return run.requeue
	}
	m.runningMu.Unlock()
	defer func() {
		m.runningMu.Lock()
		if m.running[job.ChapterID] == run {
			delete(m.running, job.ChapterID)
		}
		m.runningMu.Unlock()
		cancel()
		close(run.done)
	}()

	err := m.runJob(jobCtx, job.ID, job.ChapterID)
	if jobCtx.Err() != nil {
		m.discardPartial(job.ChapterID)
		if m.baseCtx.Err() != nil || requeue() {
			log.Printf("download: job %d (chapter %d) interrupted by shutdown; will resume on next start", job.ID, job.ChapterID)
			return
		}
		log.Printf("download: job %d (chapter %d) cancelled; discarded partial output", job.ID, job.ChapterID)
		_ = m.q.DeleteDownload(context.Background(), job.ID)
		return
	}
	if err != nil {
		log.Printf("download: job %d (chapter %d) failed: %v", job.ID, job.ChapterID, err)
		m.discardPartial(job.ChapterID)
		_ = m.q.FailDownload(ctx, sqlcgen.FailDownloadParams{
			Error: sql.NullString{String: err.Error(), Valid: true},
			ID:    job.ID,
		})
		return
	}

	if err := m.q.CompleteDownload(ctx, job.ID); err != nil {
		log.Printf("download: mark complete failed for job %d: %v", job.ID, err)
	}
}

func (m *Manager) runJob(ctx context.Context, jobID, chapterID int64) error {
	// The chapter's own source first, then the same chapter on the title's other sources.
	candidates, err := m.serving().Candidates(ctx, chapterID)
	if err != nil {
		return fmt.Errorf("resolving chapter context: %w", err)
	}
	if len(candidates) == 0 {
		return fmt.Errorf("resolving chapter context: %w", titles.ErrNoSource)
	}
	dctx := candidates[0]
	// Never download over a chapter with files on record.
	if has, err := m.hasLocalContent(ctx, chapterID, dctx.ContentType); err != nil {
		return err
	} else if has {
		log.Printf("download: chapter %d already has local files; nothing to download", chapterID)
		return nil
	}

	client, err := m.sc.Ensure(ctx)
	if err != nil {
		return fmt.Errorf("sandbox unavailable: %w", err)
	}
	release := m.sc.Hold()
	defer release()

	var firstErr error
	for i, f := range candidates {
		if i > 0 {
			log.Printf("download: chapter %d: %v; trying %s", chapterID, firstErr, f.ExtensionPackageName)
		}
		err := m.downloadFrom(ctx, jobID, client, f)
		if err == nil {
			m.serving().Worked(chapterID, f)
			return nil
		}
		// A failed source leaves only staging, and each source stages in its own folder.
		m.discardPartialAt(f)
		if ctx.Err() != nil {
			return err
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) downloadFrom(ctx context.Context, jobID int64, client *sandbox.Client, dctx sqlcgen.GetChapterDownloadContextRow) error {
	switch dctx.ContentType {
	case contenttype.Manga:
		return m.downloadManga(ctx, jobID, client, dctx)
	case contenttype.Novel:
		return m.downloadNovel(ctx, jobID, client, dctx)
	case contenttype.Anime:
		return m.downloadAnime(ctx, jobID, client, dctx)
	default:
		return fmt.Errorf("unsupported content type for download: %s", dctx.ContentType)
	}
}

func (m *Manager) DownloadsDir() string {
	m.dirMu.RLock()
	defer m.dirMu.RUnlock()
	return m.downloadsDir
}

func (m *Manager) SetDownloadsDir(dir string) {
	if strings.TrimSpace(dir) == "" {
		dir = m.mediaDir
	}
	m.dirMu.Lock()
	m.downloadsDir = dir
	m.dirMu.Unlock()
}

func (m *Manager) ImageFormat() string {
	m.formatMu.RLock()
	defer m.formatMu.RUnlock()
	return m.imageFormat
}

func (m *Manager) SetImageFormat(format string) {
	if format != "cbz" {
		format = "loose"
	}
	m.formatMu.Lock()
	m.imageFormat = format
	m.formatMu.Unlock()
}

type runningJob struct {
	cancel  context.CancelFunc
	done    chan struct{}
	requeue bool // interrupted by a downloads move: back to the queue, not failed
}

// Cancel stops the chapter's job and waits for its cleanup, so a re-enqueue right after isn't deleted by the old worker.
func (m *Manager) Cancel(ctx context.Context, chapterID int64) error {
	m.runningMu.Lock()
	run, ok := m.running[chapterID]
	m.runningMu.Unlock()
	if !ok {
		return nil
	}
	run.cancel()
	wait := time.NewTimer(30 * time.Second)
	defer wait.Stop()
	select {
	case <-run.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-wait.C:
		return fmt.Errorf("download for chapter %d did not stop within 30s", chapterID)
	}
}

func (m *Manager) Pause() {
	m.pausedMu.Lock()
	m.paused = true
	m.pausedMu.Unlock()
}

func (m *Manager) Resume() {
	m.pausedMu.Lock()
	m.paused = false
	m.pausedMu.Unlock()
	m.Wake()
}

func (m *Manager) IsPaused() bool {
	m.pausedMu.RLock()
	defer m.pausedMu.RUnlock()
	return m.paused
}

func (m *Manager) Reorder(ctx context.Context, chapterID int64, newPosition int64) error {
	target, err := m.q.GetQueuedDownloadByChapter(ctx, chapterID)
	if err != nil {
		return fmt.Errorf("chapter %d has no queued download: %w", chapterID, err)
	}

	queued, err := m.q.ListQueuedDownloads(ctx)
	if err != nil {
		return fmt.Errorf("listing queued downloads: %w", err)
	}

	reordered := make([]int64, 0, len(queued))
	for _, d := range queued {
		if d.ID != target.ID {
			reordered = append(reordered, d.ID)
		}
	}

	if newPosition < 1 {
		newPosition = 1
	}
	if newPosition > int64(len(reordered))+1 {
		newPosition = int64(len(reordered)) + 1
	}
	insertAt := int(newPosition) - 1

	final := make([]int64, 0, len(reordered)+1)
	final = append(final, reordered[:insertAt]...)
	final = append(final, target.ID)
	final = append(final, reordered[insertAt:]...)

	for i, id := range final {
		if err := m.q.SetDownloadPosition(ctx, sqlcgen.SetDownloadPositionParams{
			Position: sql.NullInt64{Int64: int64(i + 1), Valid: true},
			ID:       id,
		}); err != nil {
			return fmt.Errorf("updating position for download %d: %w", id, err)
		}
	}

	return nil
}

func (m *Manager) DeleteChapters(ctx context.Context, chapterIDs []int64) error {
	if len(chapterIDs) == 0 {
		return nil
	}
	for _, id := range chapterIDs {
		if err := m.Cancel(ctx, id); err != nil {
			return fmt.Errorf("cancelling in-flight download %d: %w", id, err)
		}
		if err := m.DeleteChapterFiles(ctx, id); err != nil {
			return fmt.Errorf("deleting chapter files %d: %w", id, err)
		}
	}
	if err := m.q.DeleteDownloadsByChapters(ctx, chapterIDs); err != nil {
		return fmt.Errorf("deleting download rows: %w", err)
	}
	return nil
}

func (m *Manager) ClearQueue(ctx context.Context) error {
	return m.q.ClearDownloads(ctx)
}

func (m *Manager) DeleteChapterFiles(ctx context.Context, chapterID int64) error {
	contentType, err := m.q.GetChapterContentType(ctx, chapterID)
	if err != nil {
		return fmt.Errorf("resolving chapter content type: %w", err)
	}

	switch contentType {
	case contenttype.Manga:
		pages, err := m.q.ListMangaPages(ctx, chapterID)
		if err != nil {
			return fmt.Errorf("listing manga pages: %w", err)
		}
		var chapterDir string
		removedArchives := map[string]bool{}
		for _, p := range pages {
			if !p.LocalPath.Valid {
				continue
			}
			if archivePath, _, ok := localsource.ParseZipPagePath(p.LocalPath.String); ok {
				if chapterDir == "" {
					chapterDir = filepath.Dir(archivePath)
				}
				if removedArchives[archivePath] {
					continue
				}
				removedArchives[archivePath] = true
				if err := os.Remove(archivePath); err != nil && !os.IsNotExist(err) {
					log.Printf("download: failed removing archive %s: %v", archivePath, err)
				}
				continue
			}
			if chapterDir == "" {
				chapterDir = filepath.Dir(p.LocalPath.String)
			}
			if err := os.Remove(p.LocalPath.String); err != nil && !os.IsNotExist(err) {
				log.Printf("download: failed removing page file %s: %v", p.LocalPath.String, err)
			}
		}
		if chapterDir != "" {
			m.removeEmptyDirs(chapterDir)
		}
		if err := m.q.DeleteMangaPages(ctx, chapterID); err != nil {
			return fmt.Errorf("deleting manga page rows: %w", err)
		}

	case contenttype.Novel:
		content, err := m.q.GetNovelChapterContent(ctx, chapterID)
		if err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("fetching novel content: %w", err)
		}
		if content.LocalPath.Valid {
			if err := os.Remove(content.LocalPath.String); err != nil && !os.IsNotExist(err) {
				log.Printf("download: failed removing novel file %s: %v", content.LocalPath.String, err)
			}
			m.removeEmptyDirs(filepath.Dir(content.LocalPath.String))
		}
		if err := m.q.DeleteNovelChapterContent(ctx, chapterID); err != nil {
			return fmt.Errorf("deleting novel content row: %w", err)
		}

	case contenttype.Anime:
		stream, err := m.q.GetAnimeEpisodeStream(ctx, chapterID)
		if err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("fetching anime stream: %w", err)
		}
		if stream.LocalPath.Valid {
			if err := os.Remove(stream.LocalPath.String); err != nil && !os.IsNotExist(err) {
				log.Printf("download: failed removing anime file %s: %v", stream.LocalPath.String, err)
			}
			m.removeEmptyDirs(filepath.Dir(stream.LocalPath.String))
		}
		if err := m.q.DeleteAnimeEpisodeStream(ctx, chapterID); err != nil {
			return fmt.Errorf("deleting anime stream row: %w", err)
		}

	default:
		return fmt.Errorf("unsupported content type for delete: %s", contentType)
	}

	// Otherwise the history row stays "done" and downloadedCount stays stale after the files are gone.
	if err := m.q.DeleteDownloadByChapter(ctx, chapterID); err != nil {
		log.Printf("download: failed clearing job row for chapter %d: %v", chapterID, err)
	}

	return nil
}

// discardPartial removes only the job's staging folder and unfinished archive.
func (m *Manager) discardPartial(chapterID int64) {
	dctx, err := m.serving().Current(context.Background(), chapterID)
	if err != nil {
		log.Printf("download: cleanup for chapter %d: %v", chapterID, err)
		return
	}
	m.discardPartialAt(dctx)
}

// discardPartialAt is discardPartial for a chapter whose fetch is already known.
func (m *Manager) discardPartialAt(dctx sqlcgen.GetChapterDownloadContextRow) {
	dir := m.buildChapterDir(dctx)
	if err := os.RemoveAll(stagingDir(dir)); err != nil {
		log.Printf("download: cleanup: removing %s: %v", stagingDir(dir), err)
	}
	_ = os.Remove(dir + ".cbz.part")
	m.removeEmptyDirs(filepath.Dir(dir))
}

// hasLocalContent reports whether the chapter has downloaded files on record.
func (m *Manager) hasLocalContent(ctx context.Context, chapterID int64, contentType string) (bool, error) {
	switch contentType {
	case contenttype.Manga:
		pages, err := m.q.ListMangaPages(ctx, chapterID)
		if err != nil {
			return false, err
		}
		for _, p := range pages {
			if p.LocalPath.Valid && p.LocalPath.String != "" {
				return true, nil
			}
		}
		return false, nil
	case contenttype.Novel:
		c, err := m.q.GetNovelChapterContent(ctx, chapterID)
		if err == sql.ErrNoRows {
			return false, nil
		}
		return err == nil && c.LocalPath.Valid && c.LocalPath.String != "", err
	case contenttype.Anime:
		s, err := m.q.GetAnimeEpisodeStream(ctx, chapterID)
		if err == sql.ErrNoRows {
			return false, nil
		}
		return err == nil && s.LocalPath.Valid && s.LocalPath.String != "", err
	}
	return false, nil
}

// SetServing shares the server's record of which source serves each chapter.
func (m *Manager) SetServing(sv *titles.Serving) { m.sv = sv }

func (m *Manager) serving() *titles.Serving {
	if m.sv == nil {
		return titles.NewServing(m.q)
	}
	return m.sv
}
