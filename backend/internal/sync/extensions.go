package sync

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/outbound"
	"tsunagu/backend/internal/repository"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
)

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
