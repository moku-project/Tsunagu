package sync

import (
	"context"
	"database/sql"
	"encoding/json"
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

	installed, err := s.q.MarkExtensionInstalled(ctx, sqlcgen.MarkExtensionInstalledParams{
		JarPath: sql.NullString{String: "", Valid: false},
		ID:      saved.ID,
	})
	if err != nil {
		return installed, err
	}
	// The sandbox loaded it while peeking, so its languages and pages are available now.
	if loaded, err := c.ListLoadedExtensions(ctx); err == nil {
		installed = s.RecordLoaded(ctx, installed, loaded.GetExtensions())
	}
	s.WakePrefetch()
	return installed, nil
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

// InstallAndLoad installs an extension from its repo and loads it into the sandbox.
func (s *Syncer) InstallAndLoad(ctx context.Context, c *sandbox.Client, packageName string) (sqlcgen.Extension, error) {
	ext, err := s.InstallExtension(ctx, packageName)
	if err != nil {
		return sqlcgen.Extension{}, err
	}
	loaded, err := c.LoadExtensions(ctx, []*sandboxv1.ExtensionToLoad{{
		ExtensionId: ext.PackageName,
		JarPath:     ext.JarPath.String,
		ContentType: sandbox.ContentTypeToProto(ext.ContentType),
		Lang:        ext.Lang,
	}})
	if err != nil {
		return sqlcgen.Extension{}, err
	}
	ext = s.RecordLoaded(ctx, ext, loaded.GetExtensions())
	s.WakePrefetch()
	return ext, nil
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
	if err := s.q.UninstallExtensionLanguages(ctx, sqlcgen.UninstallExtensionLanguagesParams{PackageName: packageName, Keep: "[]"}); err != nil {
		return sqlcgen.Extension{}, err
	}
	s.removeExtensionFiles(ext)
	return updated, nil
}

// RecordLoaded stores what the sandbox reports, with a source for each further language.
func (s *Syncer) RecordLoaded(ctx context.Context, ext sqlcgen.Extension, loaded []*sandboxv1.Extension) sqlcgen.Extension {
	keep := []string{}
	for _, l := range loaded {
		switch {
		case l.GetId() == ext.PackageName:
			ext = s.PersistExtensionMeta(ctx, ext, l)
		case repository.BasePackage(l.GetId()) == ext.PackageName:
			keep = append(keep, l.GetId())
			if err := s.q.UpsertExtensionLanguage(ctx, sqlcgen.UpsertExtensionLanguageParams{
				PackageName: l.GetId(), ContentType: strings.ToLower(l.GetContentType().String()), Lang: strings.ToLower(l.GetLang()),
				SupportsLatest: l.GetSupportsLatest(), SourceID: l.GetSourceId(), BaseUrl: l.GetBaseUrl(), ExtensionID: ext.ID,
			}); err != nil {
				log.Printf("sync: record the %s language of %s: %v", l.GetLang(), ext.PackageName, err)
			}
		}
	}
	keepJSON, _ := json.Marshal(keep)
	if err := s.q.UninstallExtensionLanguages(ctx, sqlcgen.UninstallExtensionLanguagesParams{PackageName: ext.PackageName, Keep: string(keepJSON)}); err != nil {
		log.Printf("sync: drop languages %s no longer offers: %v", ext.PackageName, err)
	}
	return ext
}

// ExtensionSources is an extension's own source, then one per further language.
func (s *Syncer) ExtensionSources(ctx context.Context, packageName string) ([]sqlcgen.Extension, error) {
	return s.q.ListExtensionSources(ctx, packageName)
}

// SetExtensionEnabled shows or hides a source for browsing; its titles keep working.
func (s *Syncer) SetExtensionEnabled(ctx context.Context, packageName string, on bool) (sqlcgen.Extension, error) {
	return s.q.SetExtensionEnabled(ctx, sqlcgen.SetExtensionEnabledParams{Enabled: on, PackageName: packageName})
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
	baseURL, sourceID := ext.BaseUrl, ext.SourceID
	if v := loaded.GetBaseUrl(); v != "" {
		baseURL = v
	}
	if v := loaded.GetSourceId(); v != 0 {
		sourceID = v
	}
	if loaded.GetSupportsLatest() == ext.SupportsLatest && baseURL == ext.BaseUrl && sourceID == ext.SourceID {
		return ext
	}
	updated, err := s.q.UpdateExtensionLoadedMeta(ctx, sqlcgen.UpdateExtensionLoadedMetaParams{
		SupportsLatest: loaded.GetSupportsLatest(),
		BaseUrl:        baseURL,
		SourceID:       sourceID,
		ID:             ext.ID,
	})
	if err != nil {
		log.Printf("sync: persisting what %s reports about itself failed: %v", ext.PackageName, err)
		return ext
	}
	return updated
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
