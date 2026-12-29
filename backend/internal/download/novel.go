package download

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/sandbox"
)

func (m *Manager) downloadNovel(ctx context.Context, jobID int64, client *sandbox.Client, dctx sqlcgen.GetChapterDownloadContextRow) error {
	text, err := client.GetChapterText(ctx, dctx.ExtensionPackageName, dctx.SourceEntryID, dctx.SourceChapterID)
	if err != nil {
		return fmt.Errorf("fetching chapter text: %w", err)
	}

	chapterDir := m.buildChapterDir(dctx)
	stage, err := newStage(chapterDir)
	if err != nil {
		return err
	}

	ext := ".html"
	if text.GetFormat() != "" && text.GetFormat() != "html" {
		ext = "." + text.GetFormat()
	}
	if err := os.WriteFile(filepath.Join(stage, "content"+ext), []byte(text.GetContent()), 0o644); err != nil {
		return fmt.Errorf("writing chapter content: %w", err)
	}
	if err := commitStage(stage, chapterDir); err != nil {
		return err
	}
	localPath := filepath.Join(chapterDir, "content"+ext)

	if err := m.q.UpsertNovelChapterContent(ctx, sqlcgen.UpsertNovelChapterContentParams{
		ChapterID: dctx.ChapterID,
		LocalPath: sql.NullString{String: localPath, Valid: true},
	}); err != nil {
		return fmt.Errorf("recording chapter content: %w", err)
	}

	return m.q.UpdateDownloadProgress(ctx, sqlcgen.UpdateDownloadProgressParams{
		Status:   "downloading",
		Progress: 1,
		ID:       jobID,
	})
}
