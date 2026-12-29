package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"tsunagu/backend/internal/anilistrl"
	"tsunagu/backend/internal/chapternum"
	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/image"
	"tsunagu/backend/internal/outbound"
	"tsunagu/backend/internal/repository"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
	"tsunagu/backend/internal/titlematch"
	"tsunagu/backend/internal/titles"
)

type Syncer struct {
	db       *sql.DB
	q        *sqlcgen.Queries
	titles   *titles.Store
	cacheDir string
	mediaDir string

	installMu   sync.Mutex
	locks       map[string]*sync.Mutex // one per extension package
	fetches     singleflight.Group
	detailsWake chan struct{}

	updateMu   sync.Mutex
	updateProg LibraryUpdateProgress

	enricher  Enricher
	recompute Recomputer

	onChecked  func(ctx context.Context, mediaID int64, newChapterIDs []int64)
	onFinished func(ctx context.Context)

	preferAPK bool
}

type Enricher interface {
	AutoEnrich(ctx context.Context, mediaID int64) error
}

type Recomputer interface {
	RecomputeMedia(ctx context.Context, mediaID int64) error
}

func (s *Syncer) SetEnricher(e Enricher)     { s.enricher = e }
func (s *Syncer) SetRecomputer(r Recomputer) { s.recompute = r }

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
	return &Syncer{db: db, q: q, titles: titles.New(db), cacheDir: cacheDir, mediaDir: mediaDir, locks: make(map[string]*sync.Mutex), detailsWake: make(chan struct{}, 1)}
}

type LibraryUpdateProgress struct {
	Running      bool
	Total        int
	Done         int
	CurrentTitle string
	NewChapters  int
	FailedTitles []string
	StartedAt    time.Time
	FinishedAt   time.Time
}

func (s *Syncer) LibraryUpdateStatus() LibraryUpdateProgress {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	p := s.updateProg
	p.FailedTitles = append([]string(nil), s.updateProg.FailedTitles...)
	return p
}

func (s *Syncer) LibraryUpdateTargets(ctx context.Context, folderID *int64) ([]int64, error) {
	if folderID == nil {
		return s.q.ListUpdateTargetMediaIDs(ctx)
	}
	rows, err := s.q.ListMediaInFolder(ctx, *folderID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, m := range rows {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

func (s *Syncer) StartLibraryUpdate(sc *sandbox.SupervisedClient, ids []int64) bool {
	s.updateMu.Lock()
	if s.updateProg.Running {
		s.updateMu.Unlock()
		return false
	}

	s.updateProg = LibraryUpdateProgress{
		Running:   true,
		Total:     len(ids),
		StartedAt: time.Now(),
	}
	s.updateMu.Unlock()

	go s.runLibraryUpdate(sc, ids)
	return true
}

func (s *Syncer) runLibraryUpdate(sc *sandbox.SupervisedClient, ids []int64) {
	ctx := context.Background()
	defer func() {
		s.updateMu.Lock()
		s.updateProg.Running = false
		s.updateProg.CurrentTitle = ""
		s.updateProg.FinishedAt = time.Now()
		s.updateMu.Unlock()
		if s.onFinished != nil {
			s.onFinished(ctx)
		}
	}()

	release := sc.Hold()
	defer release()

	if _, err := sc.Ensure(ctx); err != nil {
		s.updateMu.Lock()
		s.updateProg.FailedTitles = append(s.updateProg.FailedTitles, "sandbox unavailable: "+err.Error())
		s.updateMu.Unlock()
		return
	}

	for _, id := range ids {
		m, err := s.q.GetMedia(ctx, id)
		if err != nil {
			continue
		}

		s.updateMu.Lock()
		s.updateProg.CurrentTitle = m.Title
		s.updateMu.Unlock()

		before, _ := s.q.ListChaptersByMedia(ctx, id)

		var after []sqlcgen.Chapter
		c, err := sc.Ensure(ctx)
		if err == nil {
			after, err = s.SyncChapters(ctx, c, id)
		}
		if err != nil {
			s.updateMu.Lock()
			s.updateProg.FailedTitles = append(s.updateProg.FailedTitles, m.Title)
			s.updateProg.Done++
			s.updateMu.Unlock()
			// A failing source waits for its interval too.
			if s.onChecked != nil {
				s.onChecked(ctx, id, nil)
			}
			continue
		}
		newIDs := newChapterIDs(before, after)
		if s.onChecked != nil {
			s.onChecked(ctx, id, newIDs)
		}

		s.updateMu.Lock()
		s.updateProg.NewChapters += len(newIDs)
		s.updateProg.Done++
		s.updateMu.Unlock()
	}
}

func newChapterIDs(before, after []sqlcgen.Chapter) []int64 {
	if len(before) == 0 {
		return nil
	}
	fresh, stale := diffChapters(before, after)
	replaced := make(map[int64]bool)
	match := chapterMatcher(fresh)
	for _, old := range stale {
		if ch, ok := match(old); ok {
			replaced[ch.ID] = true
		}
	}
	var ids []int64
	for _, ch := range fresh {
		if !replaced[ch.ID] {
			ids = append(ids, ch.ID)
		}
	}
	return ids
}

// diffChapters returns newly listed chapters and known ones no longer listed.
func diffChapters(before, after []sqlcgen.Chapter) (fresh, stale []sqlcgen.Chapter) {
	known := make(map[string]bool, len(before))
	for _, ch := range before {
		known[ch.ExternalID] = true
	}
	listed := make(map[string]bool, len(after))
	for _, ch := range after {
		listed[ch.ExternalID] = true
		if !known[ch.ExternalID] {
			fresh = append(fresh, ch)
		}
	}
	for _, ch := range before {
		if !listed[ch.ExternalID] {
			stale = append(stale, ch)
		}
	}
	return fresh, stale
}

// pruneStaleChapters moves state from replaced chapters and drops the rest unless downloaded.
func pruneStaleChapters(ctx context.Context, q *sqlcgen.Queries, before, after []sqlcgen.Chapter) error {
	fresh, stale := diffChapters(before, after)
	// Far fewer chapters means the source is more likely failing.
	partial := len(after) < len(before)/2
	match := chapterMatcher(fresh)
	for _, old := range stale {
		if repl, ok := match(old); ok {
			if err := moveChapterState(ctx, q, old.ID, repl.ID); err != nil {
				return fmt.Errorf("move chapter %d to %d: %w", old.ID, repl.ID, err)
			}
		} else if partial {
			continue
		} else if has, err := q.ChapterHasDownload(ctx, old.ID); err != nil {
			return err
		} else if has {
			continue
		}
		if err := q.DeleteChapter(ctx, old.ID); err != nil {
			return fmt.Errorf("delete stale chapter %d: %w", old.ID, err)
		}
	}
	return nil
}

func moveChapterState(ctx context.Context, q *sqlcgen.Queries, from, to int64) error {
	if err := q.MoveChapterProgress(ctx, sqlcgen.MoveChapterProgressParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	if err := q.MoveChapterBookmark(ctx, sqlcgen.MoveChapterBookmarkParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	if err := q.MoveChapterDownloads(ctx, sqlcgen.MoveChapterDownloadsParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	if err := q.MoveChapterPages(ctx, sqlcgen.MoveChapterPagesParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	if err := q.MoveChapterNovelContent(ctx, sqlcgen.MoveChapterNovelContentParams{FromID: from, ToID: to}); err != nil {
		return err
	}
	return q.MoveChapterEpisodeStream(ctx, sqlcgen.MoveChapterEpisodeStreamParams{FromID: from, ToID: to})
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

func (s *Syncer) AddRepository(ctx context.Context, indexURL string, name string) (sqlcgen.Repository, error) {
	parsed, err := repository.FetchIndex(indexURL)
	if err != nil {
		return sqlcgen.Repository{}, err
	}

	repoContentType := contenttype.Manga
	if len(parsed) > 0 {
		if parsed[0].ContentType != "" {
			repoContentType = parsed[0].ContentType
		} else {
			repoContentType = repository.ClassifyContentType(parsed[0].PackageName)
		}
	}

	if name == "" {
		name = repository.DeriveRepoName(indexURL)
	}

	repo, err := s.q.GetRepositoryByURL(ctx, indexURL)
	if err != nil {
		repo, err = s.q.CreateRepository(ctx, sqlcgen.CreateRepositoryParams{
			IndexUrl:    indexURL,
			Name:        nullString(name),
			ContentType: repoContentType,
		})
		if err != nil {
			return sqlcgen.Repository{}, fmt.Errorf("create repository: %w", err)
		}
	}

	if err := s.applyRepoIndex(ctx, repo.ID, parsed); err != nil {
		return sqlcgen.Repository{}, err
	}
	return s.q.GetRepository(ctx, repo.ID)
}

func (s *Syncer) applyRepoIndex(ctx context.Context, repoID int64, parsed []repository.ParsedExtension) error {
	for _, ext := range parsed {
		contentType := ext.ContentType
		if contentType == "" {
			contentType = repository.ClassifyContentType(ext.PackageName)
		}
		if _, err := s.q.UpsertExtension(ctx, sqlcgen.UpsertExtensionParams{
			RepositoryID: repoID,
			PackageName:  ext.PackageName,
			Name:         ext.Name,
			Version:      ext.VersionName,
			ContentType:  contentType,
			Lang:         strings.ToLower(strings.TrimSpace(ext.Lang)),
			IconUrl:      nullString(ext.IconURL),
			ApkUrl:       ext.ApkURL,
			JarUrl:       nullString(ext.JarURL),
			IsNsfw:       ext.IsNsfw,
		}); err != nil && !errors.Is(err, sql.ErrNoRows) { // ErrNoRows: another repo owns this package
			return fmt.Errorf("upsert extension %s: %w", ext.PackageName, err)
		}
	}
	if err := s.q.TouchRepositorySync(ctx, repoID); err != nil {
		return fmt.Errorf("touch repository sync: %w", err)
	}
	return nil
}

func (s *Syncer) ListRepositories(ctx context.Context) ([]sqlcgen.Repository, error) {
	return s.q.ListRepositories(ctx)
}

func (s *Syncer) SyncRepository(ctx context.Context, id int64) (sqlcgen.Repository, error) {
	repo, err := s.q.GetRepository(ctx, id)
	if err != nil {
		return sqlcgen.Repository{}, fmt.Errorf("get repository %d: %w", id, err)
	}
	if strings.HasPrefix(repo.IndexUrl, "local:") {
		return repo, nil
	}
	parsed, err := repository.FetchIndex(repo.IndexUrl)
	if err != nil {
		return sqlcgen.Repository{}, err
	}
	if err := s.applyRepoIndex(ctx, repo.ID, parsed); err != nil {
		return sqlcgen.Repository{}, err
	}
	return s.q.GetRepository(ctx, repo.ID)
}

func (s *Syncer) SyncAllRepositories(ctx context.Context) ([]sqlcgen.Repository, error) {
	repos, err := s.q.ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]sqlcgen.Repository, 0, len(repos))
	for _, repo := range repos {
		if strings.HasPrefix(repo.IndexUrl, "local:") {
			out = append(out, repo)
			continue
		}
		updated, err := s.SyncRepository(ctx, repo.ID)
		if err != nil {
			log.Printf("sync repository %d (%s): %v", repo.ID, repo.IndexUrl, err)
			out = append(out, repo)
			continue
		}
		out = append(out, updated)
	}
	return out, nil
}

const sideloadRepoURL = "local:sideload"

func (s *Syncer) getOrCreateSideloadRepo(ctx context.Context) (sqlcgen.Repository, error) {
	repo, err := s.q.GetRepositoryByURL(ctx, sideloadRepoURL)
	if err == nil {
		return repo, nil
	}
	return s.q.CreateRepository(ctx, sqlcgen.CreateRepositoryParams{
		IndexUrl:    sideloadRepoURL,
		Name:        sql.NullString{String: "Sideloaded", Valid: true},
		ContentType: contenttype.Manga,
	})
}

func (s *Syncer) InstallExternalExtension(ctx context.Context, c *sandbox.Client, url string) (sqlcgen.Extension, error) {
	ext := "apk"
	switch {
	case strings.HasSuffix(url, ".jar"):
		ext = "jar"
	case strings.HasSuffix(url, ".js"):
		ext = "js"
	}

	tempPath, err := s.SideloadTempPath(ext)
	if err != nil {
		return sqlcgen.Extension{}, err
	}
	if err := outbound.DownloadFile(ctx, outbound.Client, url, tempPath); err != nil {
		return sqlcgen.Extension{}, fmt.Errorf("downloading %s: %w", url, err)
	}
	defer os.Remove(tempPath)
	return s.InstallExtensionFile(ctx, c, tempPath)
}

func (s *Syncer) SideloadTempPath(ext string) (string, error) {
	tempDir := filepath.Join(s.cacheDir, "sideload-tmp")
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return "", fmt.Errorf("creating temp dir: %w", err)
	}
	return filepath.Join(tempDir, fmt.Sprintf("sideload-%d.%s", time.Now().UnixNano(), ext)), nil
}

// The sandbox keeps its own copy, so path can be deleted afterwards.
func (s *Syncer) InstallExtensionFile(ctx context.Context, c *sandbox.Client, path string) (sqlcgen.Extension, error) {
	meta, err := c.PeekExtension(ctx, path)
	if err != nil {
		return sqlcgen.Extension{}, fmt.Errorf("inspecting extension: %w", err)
	}

	repo, err := s.getOrCreateSideloadRepo(ctx)
	if err != nil {
		return sqlcgen.Extension{}, fmt.Errorf("getting sideload repository: %w", err)
	}

	contentType := strings.ToLower(meta.ContentType.String())

	saved, err := s.q.UpsertSideloadedExtension(ctx, sqlcgen.UpsertSideloadedExtensionParams{
		RepositoryID: repo.ID,
		PackageName:  meta.PackageName,
		Name:         meta.Name,
		Version:      "unknown",
		ContentType:  contentType,
		Lang:         strings.ToLower(strings.TrimSpace(meta.Lang)),
	})
	if err != nil {
		return sqlcgen.Extension{}, fmt.Errorf("upsert extension: %w", err)
	}

	return s.q.MarkExtensionInstalled(ctx, sqlcgen.MarkExtensionInstalledParams{
		JarPath: sql.NullString{String: "", Valid: false},
		ID:      saved.ID,
	})
}

func (s *Syncer) RenameRepository(ctx context.Context, id int64, name string) (sqlcgen.Repository, error) {
	return s.q.UpdateRepositoryName(ctx, sqlcgen.UpdateRepositoryNameParams{
		Name: nullString(name),
		ID:   id,
	})
}

func (s *Syncer) DeleteRepository(ctx context.Context, id int64) error {
	// Installed extensions stay as sideloads.
	if sideload, err := s.getOrCreateSideloadRepo(ctx); err != nil {
		return fmt.Errorf("getting sideload repository: %w", err)
	} else if sideload.ID != id {
		if err := s.q.MoveInstalledExtensions(ctx, sqlcgen.MoveInstalledExtensionsParams{FromRepo: id, ToRepo: sideload.ID}); err != nil {
			return fmt.Errorf("keep installed extensions of repository %d: %w", id, err)
		}
	}
	exts, err := s.q.ListExtensionsByRepository(ctx, id)
	if err != nil {
		return fmt.Errorf("list extensions for repository %d: %w", id, err)
	}

	for _, ext := range exts {
		if err := s.q.MarkSourcesExtensionRemoved(ctx, sql.NullInt64{Int64: ext.ID, Valid: true}); err != nil {
			return fmt.Errorf("mark media for extension %s: %w", ext.PackageName, err)
		}
	}
	return s.q.DeleteRepository(ctx, id)
}

func (s *Syncer) ListAvailableExtensions(ctx context.Context, repositoryID int64) ([]sqlcgen.Extension, error) {
	return s.q.ListExtensionsByRepository(ctx, repositoryID)
}

type ExtensionQuery struct {
	RepositoryID *int64
	ContentType  string
	Lang         string
	Search       string
	Installed    *bool
	Limit        int64
	Offset       int64
}

func (s *Syncer) QueryExtensions(ctx context.Context, q ExtensionQuery) ([]sqlcgen.Extension, int64, error) {
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 60
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	repoID := sql.NullInt64{}
	if q.RepositoryID != nil {
		repoID = sql.NullInt64{Int64: *q.RepositoryID, Valid: true}
	}
	ct := sql.NullString{}
	if q.ContentType != "" {
		ct = sql.NullString{String: q.ContentType, Valid: true}
	}
	lang := sql.NullString{}
	if q.Lang != "" {
		lang = sql.NullString{String: strings.ToLower(strings.TrimSpace(q.Lang)), Valid: true}
	}
	installed := sql.NullBool{}
	if q.Installed != nil {
		installed = sql.NullBool{Bool: *q.Installed, Valid: true}
	}
	search := sql.NullString{}
	if s := strings.TrimSpace(q.Search); s != "" {
		search = sql.NullString{String: s, Valid: true}
	}

	total, err := s.q.CountExtensions(ctx, sqlcgen.CountExtensionsParams{
		RepositoryID: repoID,
		ContentType:  ct,
		Lang:         lang,
		Installed:    installed,
		Search:       search,
	})
	if err != nil {
		return nil, 0, err
	}
	items, err := s.q.QueryExtensions(ctx, sqlcgen.QueryExtensionsParams{
		RepositoryID: repoID,
		ContentType:  ct,
		Lang:         lang,
		Installed:    installed,
		Search:       search,
		Lim:          q.Limit,
		Off:          q.Offset,
	})
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Syncer) ExtensionLanguages(ctx context.Context, q ExtensionQuery) ([]string, error) {
	repoID := sql.NullInt64{}
	if q.RepositoryID != nil {
		repoID = sql.NullInt64{Int64: *q.RepositoryID, Valid: true}
	}
	ct := sql.NullString{}
	if q.ContentType != "" {
		ct = sql.NullString{String: q.ContentType, Valid: true}
	}
	installed := sql.NullBool{}
	if q.Installed != nil {
		installed = sql.NullBool{Bool: *q.Installed, Valid: true}
	}
	search := sql.NullString{}
	if s := strings.TrimSpace(q.Search); s != "" {
		search = sql.NullString{String: s, Valid: true}
	}
	return s.q.ListExtensionLanguages(ctx, sqlcgen.ListExtensionLanguagesParams{
		RepositoryID: repoID,
		ContentType:  ct,
		Installed:    installed,
		Search:       search,
	})
}

func extensionDownloadTarget(ext sqlcgen.Extension, preferAPK bool) (url string, fileExt string, err error) {
	if ext.ContentType == contenttype.Novel && strings.HasSuffix(ext.JarUrl.String, ".js") {
		return ext.JarUrl.String, "js", nil
	}
	if preferAPK && ext.ApkUrl != "" {
		return ext.ApkUrl, "apk", nil
	}
	if ext.JarUrl.Valid && ext.JarUrl.String != "" {
		return ext.JarUrl.String, "jar", nil
	}
	if ext.ApkUrl != "" {
		return ext.ApkUrl, "apk", nil
	}
	return "", "", fmt.Errorf("extension %s has no jar_url or apk_url", ext.PackageName)
}

func (s *Syncer) InstallExtension(ctx context.Context, packageName string) (sqlcgen.Extension, error) {
	if !repository.IsValidPackageName(packageName) {
		return sqlcgen.Extension{}, fmt.Errorf("invalid package name: %q", packageName)
	}

	lock := s.lockFor(packageName)
	lock.Lock()
	defer lock.Unlock()

	ext, err := s.q.GetExtensionByPackageName(ctx, packageName)
	if err != nil {
		return sqlcgen.Extension{}, fmt.Errorf("lookup extension %s: %w", packageName, err)
	}

	downloadURL, fileExt, err := extensionDownloadTarget(ext, s.preferAPK)
	if err != nil {
		return sqlcgen.Extension{}, err
	}

	path, err := repository.DownloadExtensionFile(s.cacheDir, ext.PackageName, ext.Version, downloadURL, fileExt)
	if err != nil {
		return sqlcgen.Extension{}, err
	}

	return s.q.MarkExtensionInstalled(ctx, sqlcgen.MarkExtensionInstalledParams{
		JarPath: nullString(path),
		ID:      ext.ID,
	})
}

func (s *Syncer) UninstallExtension(ctx context.Context, packageName string) (sqlcgen.Extension, error) {
	if !repository.IsValidPackageName(packageName) {
		return sqlcgen.Extension{}, fmt.Errorf("invalid package name: %q", packageName)
	}

	lock := s.lockFor(packageName)
	lock.Lock()
	defer lock.Unlock()

	ext, err := s.q.GetExtensionByPackageName(ctx, packageName)
	if err != nil {
		return sqlcgen.Extension{}, fmt.Errorf("lookup extension %s: %w", packageName, err)
	}
	updated, err := s.q.MarkExtensionUninstalled(ctx, ext.ID)
	if err != nil {
		return sqlcgen.Extension{}, err
	}
	s.removeExtensionFiles(ext)
	return updated, nil
}

func (s *Syncer) removeExtensionFiles(ext sqlcgen.Extension) {
	if ext.JarPath.Valid && ext.JarPath.String != "" {
		if err := os.Remove(ext.JarPath.String); err != nil && !os.IsNotExist(err) {
			log.Printf("uninstall: removing %s: %v", ext.JarPath.String, err)
		}
	}
	for _, e := range []string{"jar", "apk", "js"} {
		matches, _ := filepath.Glob(filepath.Join(s.cacheDir, ext.PackageName+"-*."+e))
		also, _ := filepath.Glob(filepath.Join(s.cacheDir, ext.PackageName+"."+e))
		for _, p := range append(matches, also...) {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				log.Printf("uninstall: removing %s: %v", p, err)
			} else if err == nil {
				log.Printf("uninstall: removed cached %s", filepath.Base(p))
			}
		}
	}
}

func (s *Syncer) ListInstalledExtensions(ctx context.Context) ([]sqlcgen.Extension, error) {
	return s.q.ListInstalledExtensions(ctx)
}

func (s *Syncer) PersistExtensionMeta(ctx context.Context, ext sqlcgen.Extension, loaded *sandboxv1.Extension) sqlcgen.Extension {
	if loaded == nil {
		return ext
	}
	if supportsLatest := loaded.GetSupportsLatest(); supportsLatest != ext.SupportsLatest {
		updated, err := s.q.UpdateExtensionSupportsLatest(ctx, sqlcgen.UpdateExtensionSupportsLatestParams{
			SupportsLatest: supportsLatest,
			ID:             ext.ID,
		})
		if err != nil {
			log.Printf("sync: persisting supportsLatest for %s failed: %v", ext.PackageName, err)
		} else {
			ext = updated
		}
	}
	if baseURL := loaded.GetBaseUrl(); baseURL != "" && baseURL != ext.BaseUrl {
		updated, err := s.q.UpdateExtensionBaseURL(ctx, sqlcgen.UpdateExtensionBaseURLParams{
			BaseUrl: baseURL,
			ID:      ext.ID,
		})
		if err != nil {
			log.Printf("sync: persisting baseUrl for %s failed: %v", ext.PackageName, err)
		} else {
			ext = updated
		}
	}
	if sourceID := loaded.GetSourceId(); sourceID != 0 && sourceID != ext.SourceID {
		updated, err := s.q.UpdateExtensionSourceID(ctx, sqlcgen.UpdateExtensionSourceIDParams{
			SourceID: sourceID,
			ID:       ext.ID,
		})
		if err != nil {
			log.Printf("sync: persisting sourceId for %s failed: %v", ext.PackageName, err)
		} else {
			ext = updated
		}
	}
	return ext
}

func (s *Syncer) UpdateExtension(ctx context.Context, packageName string) (sqlcgen.Extension, error) {
	if !repository.IsValidPackageName(packageName) {
		return sqlcgen.Extension{}, fmt.Errorf("invalid package name: %q", packageName)
	}

	lock := s.lockFor(packageName)
	lock.Lock()
	defer lock.Unlock()

	ext, err := s.q.GetExtensionByPackageName(ctx, packageName)
	if err != nil {
		return sqlcgen.Extension{}, fmt.Errorf("lookup extension %s: %w", packageName, err)
	}

	downloadURL, fileExt, err := extensionDownloadTarget(ext, s.preferAPK)
	if err != nil {
		return sqlcgen.Extension{}, err
	}

	oldPath := ext.JarPath
	path, err := repository.DownloadExtensionFile(s.cacheDir, ext.PackageName, ext.Version, downloadURL, fileExt)
	if err != nil {
		return sqlcgen.Extension{}, err
	}

	updated, err := s.q.MarkExtensionUpdated(ctx, sqlcgen.MarkExtensionUpdatedParams{
		JarPath: nullString(path),
		ID:      ext.ID,
	})
	if err != nil {
		return sqlcgen.Extension{}, err
	}

	if oldPath.Valid && oldPath.String != path {
		_ = os.Remove(oldPath.String)
	}
	return updated, nil
}

func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func (s *Syncer) SetReadingStatus(ctx context.Context, libraryEntryID int64, systemKey string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reading status tx: %w", err)
	}
	defer tx.Rollback()

	qtx := s.q.WithTx(tx)

	folder, err := qtx.GetFolderBySystemKey(ctx, sql.NullString{String: systemKey, Valid: true})
	if err != nil {
		return fmt.Errorf("get folder %q: %w", systemKey, err)
	}
	if folder.Kind != "reading_status" {
		return fmt.Errorf("folder %q is not a reading-status folder (kind=%s)", systemKey, folder.Kind)
	}

	if err := qtx.RemoveMediaFromFoldersByKind(ctx, sqlcgen.RemoveMediaFromFoldersByKindParams{
		MediaID: libraryEntryID,
		Kind:    "reading_status",
	}); err != nil {
		return fmt.Errorf("remove existing reading status: %w", err)
	}

	if err := qtx.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{
		MediaID:  libraryEntryID,
		FolderID: folder.ID,
	}); err != nil {
		return fmt.Errorf("add to folder %q: %w", systemKey, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reading status tx: %w", err)
	}
	return nil
}

func (s *Syncer) ResolveMedia(ctx context.Context, c *sandbox.Client, packageName, sourceEntryID string, syncChapters bool) (sqlcgen.Medium, error) {
	ext, err := s.q.GetExtensionByPackageName(ctx, packageName)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("lookup extension %s: %w", packageName, err)
	}

	// The entry may be any of a title's sources, not just its active one: opening it opens the title.
	existing, err := s.q.GetMediaBySource(ctx, sqlcgen.GetMediaBySourceParams{
		PackageName: packageName,
		ExternalID:  sourceEntryID,
	})
	if err == nil && existing.DetailsFetchedAt.Valid {

		if syncChapters {
			if _, err := s.SyncChapters(ctx, c, existing.ID); err != nil {
				return sqlcgen.Medium{}, fmt.Errorf("sync chapters for media %d: %w", existing.ID, err)
			}
		}
		_ = s.q.TouchMediaViewed(ctx, existing.ID)
		return s.q.GetMedia(ctx, existing.ID)
	}

	details, err := c.GetDetails(ctx, packageName, sourceEntryID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get details for %s/%s: %w", packageName, sourceEntryID, err)
	}

	entry, err := s.upsertEntryFromDetails(ctx, c, ext, details)
	if err != nil {
		return sqlcgen.Medium{}, err
	}

	if syncChapters {
		if _, err := s.SyncChapters(ctx, c, entry.ID); err != nil {
			return sqlcgen.Medium{}, fmt.Errorf("sync chapters for media %d: %w", entry.ID, err)
		}
	}
	_ = s.q.TouchMediaViewed(ctx, entry.ID)

	return s.q.GetMedia(ctx, entry.ID)
}

func (s *Syncer) SetInLibrary(ctx context.Context, c *sandbox.Client, mediaID int64, inLibrary bool) (sqlcgen.Medium, error) {
	m, err := s.q.GetMedia(ctx, mediaID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get media %d: %w", mediaID, err)
	}

	if inLibrary && !m.DetailsFetchedAt.Valid && m.ExtensionID.Valid {
		ext, err := s.q.GetExtension(ctx, m.ExtensionID.Int64)
		if err != nil {
			return sqlcgen.Medium{}, fmt.Errorf("get extension %d: %w", m.ExtensionID.Int64, err)
		}
		if _, err := s.ResolveMedia(ctx, c, ext.PackageName, m.ExternalID, true); err != nil {
			return sqlcgen.Medium{}, err
		}
	}

	if inLibrary {
		added, err := s.q.AddMediaToLibrary(ctx, mediaID)
		if err == nil {
			anilistrl.Go(enrichTimeout, func(ctx context.Context) { s.maybeEnrich(ctx, mediaID) })
		}
		return added, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	if err := q.RemoveMediaFromAllFolders(ctx, mediaID); err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("clear folders for media %d: %w", mediaID, err)
	}
	removed, err := q.RemoveMediaFromLibrary(ctx, mediaID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return removed, tx.Commit()
}

func (s *Syncer) AddMediaToFolder(ctx context.Context, c *sandbox.Client, mediaID, folderID int64) error {
	if _, err := s.SetInLibrary(ctx, c, mediaID, true); err != nil {
		return fmt.Errorf("add media %d to library for foldering: %w", mediaID, err)
	}
	return s.q.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{MediaID: mediaID, FolderID: folderID})
}

func chapterMatcher(newChapters []sqlcgen.Chapter) func(sqlcgen.Chapter) (sqlcgen.Chapter, bool) {
	type numScan struct {
		num  float64
		scan string
	}
	byNumScan := make(map[numScan]sqlcgen.Chapter, len(newChapters))
	byNum := make(map[float64]sqlcgen.Chapter, len(newChapters))
	for _, ch := range newChapters {
		n := chapterNumber(ch)
		if n <= 0 {
			continue
		}
		if _, ok := byNum[n]; !ok {
			byNum[n] = ch
		}
		byNumScan[numScan{n, ch.Scanlator}] = ch
	}
	return func(old sqlcgen.Chapter) (sqlcgen.Chapter, bool) {
		n := chapterNumber(old)
		if n <= 0 {
			return sqlcgen.Chapter{}, false
		}
		if ch, ok := byNumScan[numScan{n, old.Scanlator}]; ok {
			return ch, true
		}
		if ch, ok := byNum[n]; ok {
			return ch, true
		}
		return sqlcgen.Chapter{}, false
	}
}

func chapterNumber(ch sqlcgen.Chapter) float64 {
	if ch.Number.Valid && ch.Number.Float64 > 0 {
		return ch.Number.Float64
	}
	if ch.Title.Valid {
		return chapternum.FromTitle(ch.Title.String)
	}
	return 0
}

func (s *Syncer) RefreshMetadata(ctx context.Context, c *sandbox.Client, libraryEntryID int64, syncChapters bool) (sqlcgen.Medium, error) {
	if _, err := s.q.GetMedia(ctx, libraryEntryID); err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get media %d: %w", libraryEntryID, err)
	}
	sources, err := s.q.ListMediaSources(ctx, libraryEntryID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("list sources of media %d: %w", libraryEntryID, err)
	}

	// Details come from the active source.
	if len(sources) == 0 || sources[0].Kind != "extension" || !sources[0].ExtensionID.Valid {
		return sqlcgen.Medium{}, fmt.Errorf("library entry %d has no extension (extension was removed)", libraryEntryID)
	}
	active := sources[0]
	ext, err := s.q.GetExtension(ctx, active.ExtensionID.Int64)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get extension %d: %w", active.ExtensionID.Int64, err)
	}
	details, err := c.GetDetails(ctx, ext.PackageName, active.ExternalID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("get details for %s/%s: %w", ext.PackageName, active.ExternalID, err)
	}
	if _, err := s.upsertEntryFromDetails(ctx, c, ext, details); err != nil {
		return sqlcgen.Medium{}, err
	}
	medium, err := s.q.GetMedia(ctx, libraryEntryID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}

	if syncChapters {
		if _, err := s.SyncChapters(ctx, c, libraryEntryID); err != nil {
			return sqlcgen.Medium{}, fmt.Errorf("sync chapters for %d: %w", libraryEntryID, err)
		}
	}

	return medium, nil
}

// recordDetails stores what a source's details call says about its entry.
func (s *Syncer) recordDetails(ctx context.Context, ext sqlcgen.Extension, details *sandboxv1.EntryDetails) (sqlcgen.Medium, sqlcgen.MediaSource, error) {
	entry, src, err := s.titles.ForSource(ctx, listingFromDetails(ext, details))
	if err != nil {
		return entry, src, fmt.Errorf("upsert media details: %w", err)
	}
	src, err = s.learnSeasons(ctx, src, details)
	return entry, src, err
}

func (s *Syncer) upsertEntryFromDetails(ctx context.Context, c *sandbox.Client, ext sqlcgen.Extension, details *sandboxv1.EntryDetails) (sqlcgen.Medium, error) {
	entry, src, err := s.recordDetails(ctx, ext, details)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	// A fallback source's details describe it, not the title.
	if !isActiveSource(entry, src) {
		return entry, nil
	}

	coverURL := details.CoverUrl
	if coverURL == "" && entry.CoverPath.Valid {
		coverURL = entry.CoverPath.String
	}
	if coverURL != "" && !entry.CoverLocalPath.Valid {
		img, err := c.GetImageBytes(ctx, ext.PackageName, coverURL)
		if err != nil {
			log.Printf("sync: caching cover for entry %d failed: %v", entry.ID, err)
		} else {
			coverPath, err := image.SaveBytesToFile(img.GetData(), img.GetContentType(), filepath.Join(s.mediaDir, "covers"), strconv.FormatInt(entry.ID, 10))
			if err != nil {
				log.Printf("sync: saving cover for entry %d failed: %v", entry.ID, err)
			} else if err := s.q.UpdateMediaCoverLocalPath(ctx, sqlcgen.UpdateMediaCoverLocalPathParams{
				CoverLocalPath: sql.NullString{String: coverPath, Valid: true},
				ID:             entry.ID,
			}); err != nil {
				log.Printf("sync: recording cover path for entry %d failed: %v", entry.ID, err)
			}
		}
	}

	s.detailsChanged(ctx, entry.ID)
	if refreshed, err := s.q.GetMedia(ctx, entry.ID); err == nil {
		entry = refreshed
	}
	return entry, nil
}

func (s *Syncer) detailsChanged(ctx context.Context, id int64) {
	// Backgrounded: metadata lookups can take the full timeout, and this runs inside mutation resolvers.
	anilistrl.Go(enrichTimeout, func(ctx context.Context) { s.maybeEnrich(ctx, id) })
	s.rerank(ctx, id)
}

// rerank ranks titles for the content filter again after what decides it changed.
// RecordListings stores a page a source listed, in one transaction.
func (s *Syncer) RecordListings(ctx context.Context, listings []titles.Listing) ([]titles.Found, error) {
	found, err := s.titles.ForSources(ctx, listings)
	if err != nil {
		return nil, err
	}
	// Most sources list no genres, so their details are fetched in the background.
	s.WakeDetailsFetch()
	for _, f := range found {
		// Stored titles are listed by genre, so they need the rank their genres give them.
		if f.GenresAdded {
			s.rerank(ctx, f.Title.ID)
		}
	}
	return found, nil
}

func (s *Syncer) rerank(ctx context.Context, ids ...int64) {
	if s.recompute == nil {
		return
	}
	for _, id := range ids {
		if err := s.recompute.RecomputeMedia(ctx, id); err != nil {
			log.Printf("sync: content filter rank for media %d: %v", id, err)
		}
	}
}

const enrichTimeout = 30 * time.Second

func (s *Syncer) maybeEnrich(ctx context.Context, mediaID int64) {
	if s.enricher == nil {
		return
	}
	if m, err := s.q.GetMedia(ctx, mediaID); err != nil || !m.AddedAt.Valid {
		return
	}
	if err := s.enricher.AutoEnrich(ctx, mediaID); err != nil {
		log.Printf("sync: metadata auto-enrich for media %d: %v", mediaID, err)
	}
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

// hydrateWait caps the wait for a never-hydrated entry; past it the DB copy is served and the fetch keeps running.
const hydrateWait = 400 * time.Millisecond

func (s *Syncer) EnsureHydrated(ctx context.Context, sc *sandbox.SupervisedClient, id int64) (sqlcgen.Medium, error) {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	if m.DetailsFetchedAt.Valid || !m.ExtensionID.Valid {
		return m, nil
	}

	s.runShared(fmt.Sprintf("hydrate:%d", id), func() { s.hydrateNow(context.Background(), sc, id) })

	if fresh, err := s.q.GetMedia(ctx, id); err == nil {
		return fresh, nil
	}
	return m, nil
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

func (s *Syncer) hydrateNow(ctx context.Context, sc *sandbox.SupervisedClient, id int64) {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil || m.DetailsFetchedAt.Valid {
		return
	}
	ext, err := s.q.GetExtension(ctx, m.ExtensionID.Int64)
	if err != nil {
		log.Printf("hydrate media %d: get extension %d: %v", id, m.ExtensionID.Int64, err)
		return
	}
	c, err := sc.Ensure(ctx)
	if err != nil {
		log.Printf("hydrate media %d: sandbox unavailable: %v", id, err)
		return
	}
	details, err := c.GetDetails(ctx, ext.PackageName, m.ExternalID)
	if err != nil {
		log.Printf("hydrate media %d: get details for %s/%s: %v", id, ext.PackageName, m.ExternalID, err)
		return
	}
	if _, err := s.upsertEntryFromDetails(ctx, c, ext, details); err != nil {
		log.Printf("hydrate media %d: %v", id, err)
	}
}

func (s *Syncer) EnsureChapters(ctx context.Context, sc *sandbox.SupervisedClient, id int64) ([]sqlcgen.Chapter, error) {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil {
		return nil, err
	}
	if m.ChaptersSyncedAt.Valid || !m.ExtensionID.Valid {
		return s.q.ListChaptersByMedia(ctx, id)
	}

	s.runShared(fmt.Sprintf("chapters:%d", id), func() { s.syncChaptersNow(context.Background(), sc, id) })
	return s.q.ListChaptersByMedia(ctx, id)
}

func (s *Syncer) syncChaptersNow(ctx context.Context, sc *sandbox.SupervisedClient, id int64) {
	m, err := s.q.GetMedia(ctx, id)
	if err != nil || m.ChaptersSyncedAt.Valid {
		return
	}
	c, err := sc.Ensure(ctx)
	if err != nil {
		log.Printf("sync chapters media %d: sandbox unavailable: %v", id, err)
		return
	}
	if _, err := s.SyncChapters(ctx, c, id); err != nil {
		log.Printf("sync chapters media %d: %v", id, err)
	}
}

// chapterUnread holds for chapter c when no copy of its number, from any scanlator, is read; matches CountUnreadChaptersByMediaIDs.
const chapterUnread = `NOT EXISTS (SELECT 1 FROM reading_progress rp WHERE rp.chapter_id = c.id AND rp.completed = TRUE)
	AND (c.number IS NULL OR c.number <= 0 OR NOT EXISTS (
	SELECT 1 FROM chapters r JOIN reading_progress rp ON rp.chapter_id = r.id AND rp.completed = TRUE
	WHERE r.media_id = c.media_id AND r.number = c.number AND r.source_id = c.source_id))`

type LibraryQuery struct {
	ContentType    string
	InLibrary      *bool
	UnreadOnly     bool
	DownloadedOnly bool
	BookmarkedOnly bool
	TagIDs         []int64
	GenreIDs       []int64
	FolderID       *int64
	Search         string
	SortBy         string
	Ascending      bool
	Limit          int
	Offset         int

	// GenreNames match ignoring case; all of them unless AnyGenre.
	GenreNames []string
	AnyGenre   bool
	// Statuses match ignoring case and spacing, so ON_HIATUS finds "On Hiatus".
	Statuses []string

	ContentFilterRank int
}

func (s *Syncer) QueryLibrary(ctx context.Context, q LibraryQuery) ([]sqlcgen.Medium, int, error) {
	var where []string
	var args []interface{}

	switch {
	case q.InLibrary != nil && *q.InLibrary:
		where = append(where, "m.added_at IS NOT NULL")
	case q.InLibrary != nil && !*q.InLibrary:
		where = append(where, "m.added_at IS NULL")
	}
	if q.ContentType != "" {
		where = append(where, "m.content_type = ?")
		args = append(args, q.ContentType)
	}
	if q.Search != "" {
		// Any name the title goes by matches, in any script, ignoring accents and punctuation.
		cond := "m.title LIKE '%' || ? || '%'"
		args = append(args, q.Search)
		if n := titlematch.Normalize(q.Search); n != "" {
			cond = "(" + cond + " OR EXISTS (SELECT 1 FROM media_titles t WHERE t.media_id = m.id AND t.normalized LIKE '%' || ? || '%'))"
			args = append(args, n)
		}
		where = append(where, cond)
	}
	if q.FolderID != nil {
		where = append(where, "m.id IN (SELECT media_id FROM media_folders WHERE folder_id = ?)")
		args = append(args, *q.FolderID)
	}
	if len(q.TagIDs) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(q.TagIDs)), ",")
		where = append(where, "m.id IN (SELECT media_id FROM media_tags WHERE tag_id IN ("+ph+
			") GROUP BY media_id HAVING COUNT(DISTINCT tag_id) = ?)")
		for _, id := range q.TagIDs {
			args = append(args, id)
		}
		args = append(args, len(q.TagIDs))
	}
	if len(q.GenreIDs) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(q.GenreIDs)), ",")
		where = append(where, "m.id IN (SELECT media_id FROM media_genres WHERE genre_id IN ("+ph+
			") GROUP BY media_id HAVING COUNT(DISTINCT genre_id) = ?)")
		for _, id := range q.GenreIDs {
			args = append(args, id)
		}
		args = append(args, len(q.GenreIDs))
	}
	if len(q.GenreNames) > 0 {
		const hasGenre = "EXISTS (SELECT 1 FROM media_genres mg JOIN genres g ON g.id = mg.genre_id WHERE mg.media_id = m.id AND g.name COLLATE NOCASE IN (%s))"
		if q.AnyGenre {
			where = append(where, fmt.Sprintf(hasGenre, strings.TrimSuffix(strings.Repeat("?,", len(q.GenreNames)), ",")))
			for _, n := range q.GenreNames {
				args = append(args, strings.TrimSpace(n))
			}
		} else {
			for _, n := range q.GenreNames {
				where = append(where, fmt.Sprintf(hasGenre, "?"))
				args = append(args, strings.TrimSpace(n))
			}
		}
	}
	if len(q.Statuses) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(q.Statuses)), ",")
		where = append(where, "UPPER(REPLACE(TRIM(m.status), ' ', '_')) IN ("+ph+")")
		for _, s := range q.Statuses {
			args = append(args, strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", "_")))
		}
	}
	if q.ContentFilterRank > 0 {
		where = append(where, "(m.content_block_rank IS NULL OR m.content_block_rank > ?)")
		args = append(args, q.ContentFilterRank)
	}
	if q.UnreadOnly {
		where = append(where, `EXISTS (
			SELECT 1 FROM chapters c
			WHERE c.media_id = m.id AND c.source_id IN (SELECT source_id FROM active_sources) AND `+chapterUnread+`)`)
	}
	if q.BookmarkedOnly {
		where = append(where, `EXISTS (SELECT 1 FROM chapters c WHERE c.media_id = m.id AND c.bookmarked)`)
	}
	if q.DownloadedOnly {
		// IN, not a correlated EXISTS: the finished downloads are listed once instead of once per title.
		where = append(where, `m.id IN (
			SELECT c.media_id FROM downloads d JOIN chapters c ON c.id = d.chapter_id WHERE d.status = 'done')`)
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	dir := "DESC"
	if q.Ascending {
		dir = "ASC"
	}
	var orderJoin, orderSQL string
	switch q.SortBy {
	case "title":
		orderSQL = "ORDER BY m.title COLLATE NOCASE " + dir
	case "library_first":
		orderSQL = "ORDER BY m.added_at IS NULL, m.title COLLATE NOCASE " + dir
	case "last_read_at":
		orderJoin = "LEFT JOIN (SELECT media_id, MAX(updated_at) v FROM reading_progress GROUP BY media_id) rp ON rp.media_id = m.id"
		orderSQL = "ORDER BY rp.v " + dir
	case "latest_chapter_at":
		orderJoin = "LEFT JOIN (SELECT media_id, MAX(uploaded_at) v FROM chapters WHERE source_id IN (SELECT source_id FROM active_sources) GROUP BY media_id) ch ON ch.media_id = m.id"
		orderSQL = "ORDER BY ch.v " + dir
	case "unread_count":
		orderJoin = `LEFT JOIN (
			SELECT c.media_id, COUNT(DISTINCT CASE WHEN c.number > 0 THEN c.number ELSE -c.id END) v FROM chapters c
			WHERE c.source_id IN (SELECT source_id FROM active_sources) AND ` + chapterUnread + `
			GROUP BY c.media_id) uc ON uc.media_id = m.id`
		orderSQL = "ORDER BY uc.v " + dir
	default:
		orderSQL = "ORDER BY m.added_at " + dir
	}
	// Ties break by id so offset paging returns every title once.
	orderSQL += ", m.id " + dir

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM media m"+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count library: %w", err)
	}

	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	pageArgs := append(append([]interface{}{}, args...), limit, q.Offset)
	idSQL := "SELECT m.id FROM media m " + orderJoin + whereSQL + " " + orderSQL + " LIMIT ? OFFSET ?"
	rows, err := s.db.QueryContext(ctx, idSQL, pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("query library: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(ids) == 0 {
		return nil, total, nil
	}

	fetched, err := s.q.ListMediaByIDs(ctx, ids)
	if err != nil {
		return nil, 0, fmt.Errorf("hydrate library page: %w", err)
	}
	byID := make(map[int64]sqlcgen.Medium, len(fetched))
	for _, m := range fetched {
		byID[m.ID] = m
	}
	ordered := make([]sqlcgen.Medium, 0, len(ids))
	for _, id := range ids {
		if m, ok := byID[id]; ok {
			ordered = append(ordered, m)
		}
	}
	return ordered, total, nil
}

type chapterSummary struct {
	SourceID  string
	Name      string
	Number    float64
	UploadTS  int64
	Scanlator string
}

func (s *Syncer) BackfillChapterNumbers(ctx context.Context) (int, error) {
	rows, err := s.q.ListChaptersMissingNumber(ctx)
	if err != nil {
		return 0, err
	}
	fixed := 0
	for _, r := range rows {
		if !r.Title.Valid {
			continue
		}
		n := chapternum.FromTitle(r.Title.String)
		if n <= 0 {
			continue
		}
		if err := s.q.SetChapterNumber(ctx, sqlcgen.SetChapterNumberParams{
			Number: sql.NullFloat64{Float64: n, Valid: true},
			ID:     r.ID,
		}); err != nil {
			return fixed, err
		}
		fixed++
	}
	return fixed, nil
}

func (s *Syncer) fetchChapterSummaries(ctx context.Context, c *sandbox.Client, packageName, contentType, sourceEntryID string) ([]chapterSummary, error) {
	var summaries []chapterSummary
	switch contentType {
	case contenttype.Anime:
		list, err := c.GetEpisodes(ctx, packageName, sourceEntryID)
		if err != nil {
			return nil, fmt.Errorf("get episodes for %s/%s: %w", packageName, sourceEntryID, err)
		}
		for _, e := range list.Episodes {
			summaries = append(summaries, chapterSummary{
				SourceID: e.SourceEpisodeId, Name: e.Name, Number: e.Number,
				UploadTS: e.UploadTimestamp, Scanlator: e.Scanlator,
			})
		}
	default:
		list, err := c.GetChapters(ctx, packageName, sourceEntryID)
		if err != nil {
			return nil, fmt.Errorf("get chapters for %s/%s: %w", packageName, sourceEntryID, err)
		}
		for _, ch := range list.Chapters {
			summaries = append(summaries, chapterSummary{
				SourceID: ch.SourceChapterId, Name: ch.Name, Number: ch.Number,
				UploadTS: ch.UploadTimestamp, Scanlator: ch.Scanlator,
			})
		}
	}

	if chaptersAreNewestFirst(summaries) {
		for i, j := 0, len(summaries)-1; i < j; i, j = i+1, j-1 {
			summaries[i], summaries[j] = summaries[j], summaries[i]
		}
	}
	return summaries, nil
}

func chaptersAreNewestFirst(s []chapterSummary) bool {
	if len(s) < 2 {
		return false
	}
	asc, desc := 0, 0
	prev, havePrev := 0.0, false
	for _, c := range s {
		if c.Number <= 0 {
			continue
		}
		if havePrev {
			switch {
			case c.Number > prev:
				asc++
			case c.Number < prev:
				desc++
			}
		}
		prev, havePrev = c.Number, true
	}
	if asc != desc {
		return desc > asc
	}
	if a, b := s[0].UploadTS, s[len(s)-1].UploadTS; a > 0 && b > 0 && a != b {
		return a > b
	}
	return true
}

// SyncChapters fetches only the active source's chapters.
func (s *Syncer) SyncChapters(ctx context.Context, c *sandbox.Client, libraryEntryID int64) ([]sqlcgen.Chapter, error) {
	sources, err := s.q.ListMediaSources(ctx, libraryEntryID)
	if err != nil {
		return nil, fmt.Errorf("list sources of media %d: %w", libraryEntryID, err)
	}
	if len(sources) == 0 || sources[0].Kind != "extension" || !sources[0].ExtensionID.Valid {
		return nil, fmt.Errorf("media %d has no extension (extension was removed)", libraryEntryID)
	}
	if err := s.syncSourceChapters(ctx, c, sources[0]); err != nil {
		return nil, err
	}
	if err := s.q.MarkChaptersSynced(ctx, libraryEntryID); err != nil {
		log.Printf("sync: marking chapters synced for media %d failed: %v", libraryEntryID, err)
	}
	return s.q.ListChaptersByMedia(ctx, libraryEntryID)
}

func (s *Syncer) syncSourceChapters(ctx context.Context, c *sandbox.Client, src sqlcgen.MediaSource) error {
	ext, err := s.q.GetExtension(ctx, src.ExtensionID.Int64)
	if err != nil {
		return fmt.Errorf("get extension %d: %w", src.ExtensionID.Int64, err)
	}
	if ext.ContentType == contenttype.Anime && !src.HasSeasons.Valid {
		// Episodes are still worth fetching when the details aren't; whether it has seasons is learned next time.
		if details, err := c.GetDetails(ctx, ext.PackageName, src.ExternalID); err != nil {
			log.Printf("sync: get details for %s/%s: %v", ext.PackageName, src.ExternalID, err)
		} else if src, err = s.learnSeasons(ctx, src, details); err != nil {
			return err
		}
	}
	// A series' episodes belong to its seasons, each a title of its own.
	if src.HasSeasons.Bool {
		return nil
	}
	summaries, err := s.fetchChapterSummaries(ctx, c, ext.PackageName, ext.ContentType, src.ExternalID)
	if err != nil {
		return err
	}
	for i := range summaries {
		summaries[i].Number = chapternum.Resolve(summaries[i].Number, summaries[i].Name)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin chapter sync tx: %w", err)
	}
	defer tx.Rollback()
	qtx := s.q.WithTx(tx)

	existing, err := qtx.ListChaptersBySource(ctx, src.ID)
	if err != nil {
		return fmt.Errorf("list chapters of source %d: %w", src.ID, err)
	}

	chapters := make([]sqlcgen.Chapter, 0, len(summaries))
	for idx, sm := range summaries {
		var uploadedAt sql.NullInt64
		if sm.UploadTS > 0 {
			uploadedAt = sql.NullInt64{Int64: sm.UploadTS / 1000, Valid: true}
		}
		chapter, err := qtx.CreateChapter(ctx, sqlcgen.CreateChapterParams{
			MediaID:     src.MediaID,
			SourceID:    src.ID,
			ExternalID:  sm.SourceID,
			Title:       sql.NullString{String: sm.Name, Valid: sm.Name != ""},
			Number:      sql.NullFloat64{Float64: sm.Number, Valid: true},
			UploadedAt:  uploadedAt,
			SourceOrder: sql.NullInt64{Int64: int64(idx), Valid: true},
			Scanlator:   sm.Scanlator,
		})
		if err != nil {
			return fmt.Errorf("upsert chapter %s: %w", sm.SourceID, err)
		}
		chapters = append(chapters, chapter)
	}

	switch {
	case len(existing) == 0:
		// A source's first chapter list is its backlog, not new releases.
		if err := qtx.ClearChapterFirstSeen(ctx, src.ID); err != nil {
			return fmt.Errorf("clear first-seen of source %d: %w", src.ID, err)
		}
	case len(chapters) > 0:
		if err := pruneStaleChapters(ctx, qtx, existing, chapters); err != nil {
			return err
		}
	}
	if err := qtx.MarkMediaSourceChaptersSynced(ctx, src.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// RecordProgress also reports whether this call is the one that finished the chapter, so callers react once.
func (s *Syncer) RecordProgress(ctx context.Context, libraryEntryID, chapterID int64, progress float64, completed bool, positionSeconds, durationSeconds *float64) (sqlcgen.ReadingProgress, bool, error) {
	// The check and the write share a transaction, so two completions arriving together count once.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sqlcgen.ReadingProgress{}, false, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	wasDone := false
	if completed {
		prev, err := q.ListReadingProgressByChapterIDs(ctx, []int64{chapterID})
		if err != nil {
			return sqlcgen.ReadingProgress{}, false, err
		}
		for _, p := range prev {
			wasDone = wasDone || (p.MediaID == libraryEntryID && p.Completed)
		}
	}
	params := sqlcgen.RecordReadingProgressParams{
		MediaID:   libraryEntryID,
		ChapterID: chapterID,
		Progress:  progress,
		Completed: completed,
	}
	if positionSeconds != nil {
		params.PositionSeconds = sql.NullFloat64{Float64: *positionSeconds, Valid: true}
	}
	if durationSeconds != nil {
		params.DurationSeconds = sql.NullFloat64{Float64: *durationSeconds, Valid: true}
	}
	prog, err := q.RecordReadingProgress(ctx, params)
	if err != nil {
		return sqlcgen.ReadingProgress{}, false, err
	}
	return prog, completed && !wasDone, tx.Commit()
}

func (s *Syncer) MarkChapterRead(ctx context.Context, libraryEntryID, chapterID int64) (sqlcgen.ReadingProgress, bool, error) {
	return s.RecordProgress(ctx, libraryEntryID, chapterID, 1.0, true, nil, nil)
}

// PruneBrowsed deletes titles that were only ever browsed, with their cached covers, so browsing doesn't grow the database for good.
func (s *Syncer) PruneBrowsed(ctx context.Context) (int, error) {
	total := 0
	for {
		ids, err := s.q.PruneBrowsedMedia(ctx)
		if err != nil {
			return total, err
		}
		for _, id := range ids {
			for _, pattern := range []string{"%d.*", "%d-original.*", "%d-w*.*"} {
				matches, _ := filepath.Glob(filepath.Join(s.mediaDir, "covers", fmt.Sprintf(pattern, id)))
				for _, p := range matches {
					_ = os.Remove(p)
				}
			}
		}
		total += len(ids)
		if len(ids) == 0 || ctx.Err() != nil {
			return total, nil
		}
	}
}
