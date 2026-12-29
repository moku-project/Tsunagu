package download

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/db/sqlcgen"
)

func folderSegment(primary, fallback string) string {
	if name := sanitizeFilename(primary); name != "" {
		return name
	}
	return safeSegment(fallback)
}

func (m *Manager) buildChapterDir(dctx sqlcgen.GetChapterDownloadContextRow) string {
	name := chapterFolderName(dctx.ContentType, dctx.ChapterTitle, dctx.ChapterNumber, dctx.SourceChapterID)
	if dctx.NameClash {
		h := fnv.New32a()
		h.Write([]byte(dctx.SourceChapterID))
		name = fmt.Sprintf("%s [%08x]", name, h.Sum32())
	}
	return filepath.Join(
		m.DownloadsDir(),
		contenttype.Dirs[dctx.ContentType],
		folderSegment(dctx.ExtensionPackageName, dctx.ExtensionPackageName),
		folderSegment(dctx.LibraryTitle, dctx.SourceEntryID),
		name,
	)
}

func (m *Manager) removeEmptyDirs(dir string) {
	for {
		clean := filepath.Clean(dir)
		if clean == filepath.Clean(m.mediaDir) || clean == filepath.Clean(m.DownloadsDir()) || clean == "." || clean == string(filepath.Separator) {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

var safeSegmentRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func safeSegment(raw string) string {
	s := raw
	if u, err := url.QueryUnescape(raw); err == nil {
		s = u
	}
	s = strings.TrimSpace(s)
	if s != "" && len(s) <= 120 && safeSegmentRe.MatchString(s) {
		return s
	}
	sum := sha1.Sum([]byte(raw))
	return hex.EncodeToString(sum[:])
}

var illegalFilenameChars = regexp.MustCompile(`[<>:"/\\|?*{}\x00-\x1f]`)

var looksLikeStructuredDataRe = regexp.MustCompile(`^\\s*[\\{\\[]`)

func sanitizeFilename(s string) string {
	if looksLikeStructuredDataRe.MatchString(s) {
		return ""
	}
	s = strings.TrimSpace(s)
	s = illegalFilenameChars.ReplaceAllString(s, "_")
	s = strings.Trim(s, " .")
	if s == "" {
		return ""
	}
	if len(s) > 150 {
		s = s[:150]
	}
	return s
}

func formatChapterNumber(n float64) string {
	if n == math.Trunc(n) {
		return strconv.FormatFloat(n, 'f', 0, 64)
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}

func chapterFolderName(contentType string, title sql.NullString, number sql.NullFloat64, fallbackID string) string {
	noun := "Chapter"
	if contentType == contenttype.Anime {
		noun = "Episode"
	}

	hasTitle := title.Valid && sanitizeFilename(title.String) != ""

	if hasTitle && number.Valid {
		numStr := formatChapterNumber(number.Float64)
		prefixPattern := regexp.MustCompile(`(?i)^` + regexp.QuoteMeta(noun) + `\s+0*` + regexp.QuoteMeta(numStr) + `\b`)
		if prefixPattern.MatchString(strings.TrimSpace(title.String)) {
			return sanitizeFilename(title.String)
		}
	}

	switch {
	case hasTitle && number.Valid:
		return sanitizeFilename(fmt.Sprintf("%s %s - %s", noun, formatChapterNumber(number.Float64), title.String))
	case hasTitle:
		return sanitizeFilename(title.String)
	case number.Valid:
		return sanitizeFilename(fmt.Sprintf("%s %s", noun, formatChapterNumber(number.Float64)))
	default:
		return safeSegment(fallbackID)
	}
}

// stagingDir is where a chapter is written until it is complete.
func stagingDir(chapterDir string) string { return chapterDir + ".part" }

// newStage makes an empty staging folder for chapterDir.
func newStage(chapterDir string) (string, error) {
	stage := stagingDir(chapterDir)
	if err := os.RemoveAll(stage); err != nil {
		return "", fmt.Errorf("clearing staging dir: %w", err)
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "", fmt.Errorf("creating chapter dir: %w", err)
	}
	return stage, nil
}

func commitStage(stage, chapterDir string) error {
	if err := os.RemoveAll(chapterDir); err != nil {
		return fmt.Errorf("replacing %s: %w", chapterDir, err)
	}
	if err := os.Rename(stage, chapterDir); err != nil {
		return fmt.Errorf("finalizing chapter dir: %w", err)
	}
	return nil
}
