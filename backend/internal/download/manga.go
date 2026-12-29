package download

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/image"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/sandbox"
)

func (m *Manager) downloadManga(ctx context.Context, jobID int64, client *sandbox.Client, dctx sqlcgen.GetChapterDownloadContextRow) error {
	pages, err := client.GetPages(ctx, dctx.ExtensionPackageName, dctx.SourceEntryID, dctx.SourceChapterID)
	if err != nil {
		return fmt.Errorf("fetching page list: %w", err)
	}
	urls := pages.GetPageUrls()
	if len(urls) == 0 {
		return fmt.Errorf("source returned no pages")
	}

	if m.ImageFormat() == "cbz" {
		return m.downloadMangaCBZ(ctx, jobID, client, dctx, urls)
	}

	chapterDir := m.buildChapterDir(dctx)
	stage, err := newStage(chapterDir)
	if err != nil {
		return err
	}

	total := len(urls)
	files := make([]string, total)
	for i, pageURL := range urls {
		img, err := client.GetImageBytes(ctx, dctx.ExtensionPackageName, pageURL)
		if err != nil {
			return fmt.Errorf("fetching page %d: %w", i+1, err)
		}

		ext := image.ExtFromContentType(img.GetContentType())
		fileName := fmt.Sprintf("%03d%s", i+1, ext)
		if err := os.WriteFile(filepath.Join(stage, fileName), img.GetData(), 0o644); err != nil {
			return fmt.Errorf("writing page %d: %w", i+1, err)
		}
		files[i] = fileName

		progress := float64(i+1) / float64(total)
		if err := m.q.UpdateDownloadProgress(ctx, sqlcgen.UpdateDownloadProgressParams{
			Status:   "downloading",
			Progress: progress,
			ID:       jobID,
		}); err != nil {
			log.Printf("download: progress update failed for job %d: %v", jobID, err)
		}
	}

	if err := commitStage(stage, chapterDir); err != nil {
		return err
	}
	paths := make([]string, len(files))
	for i, fileName := range files {
		paths[i] = filepath.Join(chapterDir, fileName)
	}
	return m.recordPages(ctx, dctx.ChapterID, paths)
}

func (m *Manager) downloadMangaCBZ(ctx context.Context, jobID int64, client *sandbox.Client, dctx sqlcgen.GetChapterDownloadContextRow, urls []string) error {
	chapterDir := m.buildChapterDir(dctx)
	if err := os.MkdirAll(filepath.Dir(chapterDir), 0o755); err != nil {
		return fmt.Errorf("creating chapter parent dir: %w", err)
	}
	archivePath := chapterDir + ".cbz"
	tmpPath := archivePath + ".part"

	f, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("creating archive: %w", err)
	}
	zw := zip.NewWriter(f)

	total := len(urls)
	entries := make([]string, total)
	for i, pageURL := range urls {
		img, err := client.GetImageBytes(ctx, dctx.ExtensionPackageName, pageURL)
		if err != nil {
			zw.Close()
			f.Close()
			os.Remove(tmpPath)
			return fmt.Errorf("fetching page %d: %w", i+1, err)
		}

		entryName := fmt.Sprintf("%03d%s", i+1, image.ExtFromContentType(img.GetContentType()))
		entries[i] = entryName
		w, err := zw.CreateHeader(&zip.FileHeader{Name: entryName, Method: zip.Store})
		if err == nil {
			_, err = w.Write(img.GetData())
		}
		if err != nil {
			zw.Close()
			f.Close()
			os.Remove(tmpPath)
			return fmt.Errorf("packing page %d: %w", i+1, err)
		}

		progress := float64(i+1) / float64(total)
		if err := m.q.UpdateDownloadProgress(ctx, sqlcgen.UpdateDownloadProgressParams{
			Status:   "downloading",
			Progress: progress,
			ID:       jobID,
		}); err != nil {
			log.Printf("download: progress update failed for job %d: %v", jobID, err)
		}
	}

	if err := zw.Close(); err != nil {
		f.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("closing archive: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("closing archive: %w", err)
	}
	if err := os.Rename(tmpPath, archivePath); err != nil {
		return fmt.Errorf("finalizing archive: %w", err)
	}

	paths := make([]string, len(entries))
	for i, entryName := range entries {
		paths[i] = localsource.ZipPagePath(archivePath, entryName)
	}
	return m.recordPages(ctx, dctx.ChapterID, paths)
}

// All or none, so a half-recorded chapter never passes for downloaded on a retry.
func (m *Manager) recordPages(ctx context.Context, chapterID int64, paths []string) error {
	return m.inTx(ctx, func(q *sqlcgen.Queries) error {
		for i, p := range paths {
			if err := q.UpsertMangaPage(ctx, sqlcgen.UpsertMangaPageParams{
				ChapterID:  chapterID,
				PageNumber: int64(i + 1),
				LocalPath:  sql.NullString{String: p, Valid: true},
			}); err != nil {
				return fmt.Errorf("recording page %d: %w", i+1, err)
			}
		}
		return nil
	})
}
