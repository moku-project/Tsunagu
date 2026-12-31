package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/repository"
)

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

	repo, found, err := s.repoInFolder(ctx, indexURL)
	if err != nil {
		return sqlcgen.Repository{}, err
	}
	if found && repo.IndexUrl != indexURL {
		// The link just added works, so it replaces whatever the repo was stored under.
		if err := s.q.UpdateRepositoryURL(ctx, sqlcgen.UpdateRepositoryURLParams{IndexUrl: indexURL, ID: repo.ID}); err != nil {
			return sqlcgen.Repository{}, fmt.Errorf("update repository url: %w", err)
		}
	}
	if !found {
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

// repoInFolder finds the repo already added from the same folder, whichever index file it was added by.
func (s *Syncer) repoInFolder(ctx context.Context, indexURL string) (sqlcgen.Repository, bool, error) {
	repos, err := s.q.ListRepositories(ctx)
	if err != nil {
		return sqlcgen.Repository{}, false, fmt.Errorf("list repositories: %w", err)
	}
	folder := repository.RepoFolder(indexURL)
	for _, r := range repos {
		if repository.RepoFolder(r.IndexUrl) == folder {
			return r, true, nil
		}
	}
	return sqlcgen.Repository{}, false, nil
}

func (s *Syncer) applyRepoIndex(ctx context.Context, repoID int64, parsed []repository.ParsedExtension) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	if err := q.ClearRepositorySources(ctx, repoID); err != nil {
		return fmt.Errorf("clear repository sources: %w", err)
	}
	for _, ext := range parsed {
		contentType := ext.ContentType
		if contentType == "" {
			contentType = repository.ClassifyContentType(ext.PackageName)
		}
		for _, src := range ext.Sources {
			if err := q.AddRepositorySource(ctx, sqlcgen.AddRepositorySourceParams{
				SourceID: src.ID, RepositoryID: repoID, PackageName: ext.PackageName, Name: src.Name, Lang: src.Lang,
			}); err != nil {
				return fmt.Errorf("add source %d of %s: %w", src.ID, ext.PackageName, err)
			}
		}
		if _, err := q.UpsertExtension(ctx, sqlcgen.UpsertExtensionParams{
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
	if err := q.TouchRepositorySync(ctx, repoID); err != nil {
		return fmt.Errorf("touch repository sync: %w", err)
	}
	return tx.Commit()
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

// SyncStaleRepositories refetches repos not synced within maxAge, so extension updates show without a manual refresh.
func (s *Syncer) SyncStaleRepositories(ctx context.Context, maxAge time.Duration) {
	repos, err := s.q.ListRepositories(ctx)
	if err != nil {
		log.Printf("list repositories: %v", err)
		return
	}
	for _, repo := range repos {
		if strings.HasPrefix(repo.IndexUrl, "local:") || (repo.LastSyncedAt.Valid && time.Since(repo.LastSyncedAt.Time) < maxAge) {
			continue
		}
		if _, err := s.SyncRepository(ctx, repo.ID); err != nil {
			log.Printf("sync repository %d (%s): %v", repo.ID, repo.IndexUrl, err)
		}
	}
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
