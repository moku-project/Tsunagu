package download

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
)

type MigrateFormatResult struct {
	ChaptersMigrated      int64
	PagesMigrated         int64
	ChaptersFailed        int64
	ChaptersAlreadyTarget int64
}

// MigrateMangaFormat repacks downloaded chapters between loose images and CBZ.
func (m *Manager) MigrateMangaFormat(ctx context.Context, target string) (MigrateFormatResult, error) {
	if target != "loose" && target != "cbz" {
		return MigrateFormatResult{}, fmt.Errorf("unknown manga download format %q", target)
	}

	rows, err := m.q.ListSourceMangaPagePaths(ctx)
	if err != nil {
		return MigrateFormatResult{}, fmt.Errorf("listing manga pages: %w", err)
	}

	byChapter := map[int64][]sqlcgen.MangaPage{}
	for _, r := range rows {
		byChapter[r.ChapterID] = append(byChapter[r.ChapterID], r)
	}

	downloads := filepath.Join(m.DownloadsDir(), contentTypeDir("manga"))
	var res MigrateFormatResult
	for chapterID, pages := range byChapter {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if len(pages) == 0 || !pages[0].LocalPath.Valid {
			continue
		}
		sort.Slice(pages, func(i, j int) bool { return pages[i].PageNumber < pages[j].PageNumber })

		// Only chapters this manager downloaded are repacked. A row pointing
		// anywhere else (a library folder, an older downloads folder) is the
		// user's own file, which must never be unpacked or deleted.
		if !allPagesUnder(downloads, pages) {
			continue
		}

		_, _, isArchive := localsource.ParseZipPagePath(pages[0].LocalPath.String)
		if (target == "cbz") == isArchive {
			res.ChaptersAlreadyTarget++
			continue
		}

		var migrateErr error
		if target == "cbz" {
			migrateErr = m.packChapterToCBZ(ctx, chapterID, pages)
		} else {
			migrateErr = m.unpackChapterFromCBZ(ctx, chapterID, pages)
		}
		if migrateErr != nil {
			log.Printf("download: migrating chapter %d to %s failed: %v", chapterID, target, migrateErr)
			res.ChaptersFailed++
			continue
		}
		log.Printf("download: migrated chapter %d to %s (%d pages)", chapterID, target, len(pages))
		res.ChaptersMigrated++
		res.PagesMigrated += int64(len(pages))
	}
	log.Printf("download: format migration to %s done -- %d chapters migrated, %d pages, %d already %s, %d failed",
		target, res.ChaptersMigrated, res.PagesMigrated, res.ChaptersAlreadyTarget, target, res.ChaptersFailed)

	return res, nil
}

func (m *Manager) packChapterToCBZ(ctx context.Context, chapterID int64, pages []sqlcgen.MangaPage) error {
	chapterDir := filepath.Dir(pages[0].LocalPath.String)
	archivePath := chapterDir + ".cbz"
	tmpPath := archivePath + ".part"

	f, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("creating archive: %w", err)
	}
	zw := zip.NewWriter(f)

	entries := make([]string, len(pages))
	for i, p := range pages {
		entryName := filepath.Base(p.LocalPath.String)
		entries[i] = entryName

		src, err := os.Open(p.LocalPath.String)
		if err != nil {
			zw.Close()
			f.Close()
			os.Remove(tmpPath)
			return fmt.Errorf("opening page %d: %w", p.PageNumber, err)
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: entryName, Method: zip.Store})
		if err == nil {
			_, err = io.Copy(w, src)
		}
		src.Close()
		if err != nil {
			zw.Close()
			f.Close()
			os.Remove(tmpPath)
			return fmt.Errorf("packing page %d: %w", p.PageNumber, err)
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

	for i, p := range pages {
		if err := m.q.SetMangaPagePath(ctx, sqlcgen.SetMangaPagePathParams{
			LocalPath:  sql.NullString{String: localsource.ZipPagePath(archivePath, entries[i]), Valid: true},
			ChapterID:  chapterID,
			PageNumber: p.PageNumber,
		}); err != nil {
			return fmt.Errorf("updating page %d: %w", p.PageNumber, err)
		}
	}

	for _, p := range pages {
		if err := os.Remove(p.LocalPath.String); err != nil && !os.IsNotExist(err) {
			log.Printf("download: migrating chapter %d to cbz: failed removing old page %s: %v", chapterID, p.LocalPath.String, err)
		}
	}
	m.removeEmptyDirs(chapterDir)
	return nil
}

func (m *Manager) unpackChapterFromCBZ(ctx context.Context, chapterID int64, pages []sqlcgen.MangaPage) error {
	archivePath, _, ok := localsource.ParseZipPagePath(pages[0].LocalPath.String)
	if !ok {
		return fmt.Errorf("chapter %d page 1 is not archived", chapterID)
	}
	// Entry names come from the archive. One that isn't a plain file name
	// (absolute, "..", a subfolder) could write outside the chapter folder.
	for _, p := range pages {
		if _, entryName, ok := localsource.ParseZipPagePath(p.LocalPath.String); ok && !safeEntryName(entryName) {
			return fmt.Errorf("page %d has an unsafe archive entry name %q", p.PageNumber, entryName)
		}
	}
	chapterDir := archivePath[:len(archivePath)-len(filepath.Ext(archivePath))]
	if err := os.MkdirAll(chapterDir, 0o755); err != nil {
		return fmt.Errorf("creating chapter dir: %w", err)
	}

	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("opening archive: %w", err)
	}
	byName := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		byName[f.Name] = f
	}

	for _, p := range pages {
		_, entryName, ok := localsource.ParseZipPagePath(p.LocalPath.String)
		if !ok {
			continue
		}
		zf, ok := byName[entryName]
		if !ok {
			zr.Close()
			return fmt.Errorf("page %d missing from archive", p.PageNumber)
		}
		rc, err := zf.Open()
		if err != nil {
			zr.Close()
			return fmt.Errorf("reading page %d: %w", p.PageNumber, err)
		}
		localPath := filepath.Join(chapterDir, entryName)
		dst, err := os.Create(localPath)
		if err != nil {
			rc.Close()
			zr.Close()
			return fmt.Errorf("writing page %d: %w", p.PageNumber, err)
		}
		_, copyErr := io.Copy(dst, rc)
		rc.Close()
		dst.Close()
		if copyErr != nil {
			zr.Close()
			return fmt.Errorf("writing page %d: %w", p.PageNumber, copyErr)
		}

		if err := m.q.SetMangaPagePath(ctx, sqlcgen.SetMangaPagePathParams{
			LocalPath:  sql.NullString{String: localPath, Valid: true},
			ChapterID:  chapterID,
			PageNumber: p.PageNumber,
		}); err != nil {
			zr.Close()
			return fmt.Errorf("updating page %d: %w", p.PageNumber, err)
		}
	}

	if err := zr.Close(); err != nil {
		return fmt.Errorf("closing archive: %w", err)
	}
	_ = os.Remove(archivePath)
	return nil
}

// pageFile is the file a page row lives in: the archive for a CBZ page, the
// image itself otherwise.
func pageFile(localPath string) string {
	if archivePath, _, ok := localsource.ParseZipPagePath(localPath); ok {
		return archivePath
	}
	return localPath
}

func allPagesUnder(root string, pages []sqlcgen.MangaPage) bool {
	for _, p := range pages {
		if !p.LocalPath.Valid || !withinDir(root, pageFile(p.LocalPath.String)) {
			return false
		}
	}
	return true
}

// withinDir reports whether p lies strictly inside root, comparing cleaned
// absolute paths.
func withinDir(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absP, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	return isSubpath(absRoot, absP)
}

// safeEntryName accepts an archive entry name only when it names a plain file
// in the archive's root, so extracting it can't write outside the chapter
// folder.
func safeEntryName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	if filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return false
	}
	return true
}
