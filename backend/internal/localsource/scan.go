package localsource

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"tsunagu/backend/internal/anilistrl"
	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/image"
	"tsunagu/backend/internal/titles"
)

type Enricher interface {
	AutoEnrich(ctx context.Context, mediaID int64) error
}

type Scanner struct {
	q        *sqlcgen.Queries
	db       *sql.DB // for transactions; see SetDB
	mediaDir string
	enricher Enricher

	dirMu    sync.RWMutex
	localDir string // overrides the default {mediaDir}/local when set; see SetLocalDir
}

func New(q *sqlcgen.Queries, mediaDir string) *Scanner {
	return &Scanner{q: q, mediaDir: mediaDir}
}

func (s *Scanner) SetEnricher(e Enricher) { s.enricher = e }

func (s *Scanner) SetDB(db *sql.DB) { s.db = db }

func (s *Scanner) inTx(ctx context.Context, fn func(*sqlcgen.Queries) error) error {
	if s.db == nil {
		return fn(s.q)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(s.q.WithTx(tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ExtensionName marks a local-source title in media.extension_name.
const ExtensionName = "Local"

// chapterWriter writes one local title's chapter rows.
type chapterWriter struct {
	q          *sqlcgen.Queries
	mediaID    int64
	sourceID   int64
	externalID string
}

func (s *Scanner) LocalDir() string {
	s.dirMu.RLock()
	defer s.dirMu.RUnlock()
	if s.localDir != "" {
		return s.localDir
	}
	return s.DefaultDir()
}

func (s *Scanner) DefaultDir() string { return filepath.Join(s.mediaDir, "local") }

func (s *Scanner) SetLocalDir(dir string) {
	s.dirMu.Lock()
	s.localDir = strings.TrimSpace(dir)
	s.dirMu.Unlock()
}

type Result struct {
	MediaTouched  int `json:"mediaTouched"`
	ChaptersAdded int `json:"chaptersAdded"`
	FilesLinked   int `json:"filesLinked"`
	RowsPruned    int `json:"rowsPruned"`
}

// A singular "novel" folder is accepted alongside "novels".
func kindOfDir(name string) (string, bool) {
	name = strings.ToLower(name)
	for _, ct := range contenttype.All {
		if name == ct || name == contenttype.Dirs[ct] {
			return ct, true
		}
	}
	return "", false
}

func ParseLocalExternalID(externalID string) (contentType string, ok bool) {
	rest, found := strings.CutPrefix(externalID, "local:")
	if !found {
		return "", false
	}
	seg, _, _ := strings.Cut(rest, "/")
	return kindOfDir(seg)
}

var textExts = map[string]bool{
	".txt": true, ".html": true, ".htm": true, ".xhtml": true, ".md": true,
}
var bookExts = map[string]bool{
	".epub": true,
	".docx": true,
}
var videoExts = map[string]bool{
	".mp4": true, ".mkv": true, ".webm": true, ".m4v": true, ".avi": true, ".mov": true,
}
var archiveExts = map[string]bool{
	".cbz": true, ".zip": true, ".cbr": true, ".rar": true,
	".cb7": true, ".7z": true, ".cbt": true, ".tar": true, ".pdf": true,
}

func (s *Scanner) Scan(ctx context.Context) (Result, error) {
	var res Result

	root := s.LocalDir()
	if fi, err := os.Stat(root); err == nil && fi.IsDir() {
		kinds, _ := os.ReadDir(root)
		for _, kd := range kinds {
			if !kd.IsDir() {
				continue
			}
			ct, ok := kindOfDir(kd.Name())
			if !ok {
				log.Printf("local source: skipping %q — top-level folder must be named manga, anime, or novels", kd.Name())
				continue
			}
			if err := s.ingestKind(ctx, filepath.Join(root, kd.Name()), kd.Name(), ct, &res); err != nil {
				return res, err
			}
		}
	}

	pruned, err := s.prune(ctx)
	if err != nil {
		return res, err
	}
	res.RowsPruned = pruned
	return res, nil
}

func (s *Scanner) ingestKind(ctx context.Context, kindDir, kindSegment, ct string, res *Result) error {
	dirs, err := os.ReadDir(kindDir)
	if err != nil {
		return err
	}
	for _, td := range dirs {
		if !td.IsDir() {
			continue
		}
		title := td.Name()
		titleDir := filepath.Join(kindDir, title)
		externalID := "local:" + strings.ToLower(kindSegment) + "/" + title

		if ctx.Err() != nil {
			return ctx.Err()
		}
		media, err := s.upsertMedia(ctx, externalID, ct, title, findCover(titleDir))
		if err != nil {
			log.Printf("local source: skipping %q: %v", title, err)
			continue
		}
		src, err := titles.EnsureLocalSource(ctx, s.q, media)
		if err != nil {
			log.Printf("local source: skipping %q: %v", title, err)
			continue
		}
		res.MediaTouched++

		entries, _ := os.ReadDir(titleDir)
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
				continue
			}
			if ct == contenttype.Manga && archiveExts[strings.ToLower(filepath.Ext(e.Name()))] {
				names = append(names, e.Name())
				continue
			}
			if ct == contenttype.Novel && bookExts[strings.ToLower(filepath.Ext(e.Name()))] {
				names = append(names, e.Name())
				continue
			}
			if isCoverFilename(e.Name()) {
				continue
			}
			log.Printf("local source: skipping %q in %q — loose files aren't chapters; put them in a chapter subfolder"+
				" or, for manga, a .cbz/.zip file", e.Name(), titleDir)
		}
		sort.Sort(naturalSort(names))

		stamp := titleStamp(titleDir, names)
		if prev, err := s.q.GetLocalTitleStamp(ctx, titleDir); err == nil && stamp != "" && prev == stamp {
			continue
		}
		failed := false
		for idx, chapName := range names {
			chapPath := filepath.Join(titleDir, chapName)
			var (
				created bool
				linked  int
				err     error
			)
			ext := strings.ToLower(filepath.Ext(chapName))
			// One transaction per chapter: a bad file rolls back only itself and the scan goes on.
			err = s.inTx(ctx, func(q *sqlcgen.Queries) error {
				w := chapterWriter{q: q, mediaID: media.ID, sourceID: src.ID, externalID: externalID}
				var err error
				switch {
				case ct == contenttype.Manga && archiveExts[ext]:
					name := strings.TrimSuffix(chapName, filepath.Ext(chapName))
					created, linked, err = w.ingestArchiveChapter(ctx, name, chapPath, idx)
				case ct == contenttype.Novel && ext == ".epub":
					created, linked, err = w.ingestEpubBook(ctx, chapPath, idx)
				case ct == contenttype.Novel && ext == ".docx":
					created, linked, err = w.ingestDocxBook(ctx, chapPath, idx)
				default:
					created, linked, err = w.ingestChapter(ctx, ct, chapName, chapPath, idx)
				}
				return err
			})
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				log.Printf("local source: skipping chapter %q/%q: %v", title, chapName, err)
				failed = true
				continue
			}
			if created {
				res.ChaptersAdded++
			}
			res.FilesLinked += linked
		}
		// A title with a failed chapter keeps no stamp, so the next scan tries it again.
		if !failed && stamp != "" {
			if err := s.q.SetLocalTitleStamp(ctx, sqlcgen.SetLocalTitleStampParams{Path: titleDir, MediaID: media.ID, Stamp: stamp}); err != nil {
				log.Printf("local source: recording scan of %q: %v", title, err)
			}
		}
	}
	return nil
}

func (w chapterWriter) upsertChapterRow(ctx context.Context, chapName string, idx int) (sqlcgen.Chapter, bool, error) {
	return w.upsertChapterRowNamed(ctx, chapName, chapName, idx)
}

func (w chapterWriter) upsertChapterRowNamed(ctx context.Context, key, title string, idx int) (sqlcgen.Chapter, bool, error) {
	chExternalID := w.externalID + "/" + key
	_, getErr := w.q.GetChapterBySourceAndExternalID(ctx, sqlcgen.GetChapterBySourceAndExternalIDParams{
		SourceID:   w.sourceID,
		ExternalID: chExternalID,
	})
	created := getErr == sql.ErrNoRows

	num := parseLeadingNumber(key)
	if num < 0 {
		num = float64(idx + 1)
	}
	ch, err := w.q.CreateChapter(ctx, sqlcgen.CreateChapterParams{
		MediaID:     w.mediaID,
		SourceID:    w.sourceID,
		ExternalID:  chExternalID,
		Title:       sql.NullString{String: title, Valid: true},
		Number:      sql.NullFloat64{Float64: num, Valid: true},
		SourceOrder: sql.NullInt64{Int64: int64(idx), Valid: true},
	})
	return ch, created, err
}

func (w chapterWriter) ingestArchiveChapter(ctx context.Context, chapName, archivePath string, idx int) (created bool, linked int, err error) {
	names, err := listArchiveImageNames(archivePath)
	if err != nil {
		return false, 0, err
	}
	sort.Sort(naturalSort(names))

	ch, created, err := w.upsertChapterRow(ctx, chapName, idx)
	if err != nil {
		return created, 0, err
	}

	if err := w.q.DeleteMangaPages(ctx, ch.ID); err != nil {
		return created, 0, err
	}
	page := 0
	for _, name := range names {
		page++
		if err := w.q.UpsertMangaPage(ctx, sqlcgen.UpsertMangaPageParams{
			ChapterID:  ch.ID,
			PageNumber: int64(page),
			LocalPath:  sql.NullString{String: ZipPagePath(archivePath, name), Valid: true},
		}); err != nil {
			return created, linked, err
		}
		linked++
	}
	return created, linked, nil
}

func (w chapterWriter) ingestEpubBook(ctx context.Context, epubPath string, startIdx int) (created bool, linked int, err error) {
	chapters, err := ParseEpubSpine(epubPath)
	if err != nil {
		return false, 0, err
	}
	for i, c := range chapters {
		ch, chCreated, err := w.upsertChapterRowNamed(ctx, c.EntryPath, c.Title, startIdx+i)
		if err != nil {
			return created, linked, err
		}
		if chCreated {
			created = true
		}
		if err := w.q.UpsertNovelChapterContent(ctx, sqlcgen.UpsertNovelChapterContentParams{
			ChapterID: ch.ID,
			LocalPath: sql.NullString{String: ZipPagePath(epubPath, c.EntryPath), Valid: true},
		}); err != nil {
			return created, linked, err
		}
		linked++
	}
	return created, linked, nil
}

func (w chapterWriter) ingestDocxBook(ctx context.Context, docxPath string, idx int) (created bool, linked int, err error) {
	key := filepath.Base(docxPath)
	title := strings.TrimSuffix(key, filepath.Ext(key))
	ch, created, err := w.upsertChapterRowNamed(ctx, key, title, idx)
	if err != nil {
		return created, 0, err
	}
	if err := w.q.UpsertNovelChapterContent(ctx, sqlcgen.UpsertNovelChapterContentParams{
		ChapterID: ch.ID,
		LocalPath: sql.NullString{String: DocxBookPath(docxPath), Valid: true},
	}); err != nil {
		return created, 0, err
	}
	return created, 1, nil
}

func (w chapterWriter) ingestChapter(ctx context.Context, ct, chapName, chapDir string, idx int) (created bool, linked int, err error) {
	entries, err := os.ReadDir(chapDir)
	if err != nil {
		return false, 0, err
	}
	files := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			files = append(files, e.Name())
		}
	}
	sort.Sort(naturalSort(files))

	ch, created, err := w.upsertChapterRow(ctx, chapName, idx)
	if err != nil {
		return created, 0, err
	}

	switch ct {
	case contenttype.Manga:

		if err := w.q.DeleteMangaPages(ctx, ch.ID); err != nil {
			return created, 0, err
		}
		page := 0
		for _, f := range files {
			if !image.IsImageName(f) {
				continue
			}
			page++
			if err := w.q.UpsertMangaPage(ctx, sqlcgen.UpsertMangaPageParams{
				ChapterID:  ch.ID,
				PageNumber: int64(page),
				LocalPath:  sql.NullString{String: filepath.Join(chapDir, f), Valid: true},
			}); err != nil {
				return created, linked, err
			}
			linked++
		}
	case contenttype.Novel:
		if f := firstMatch(files, textExts); f != "" {
			if err := w.q.UpsertNovelChapterContent(ctx, sqlcgen.UpsertNovelChapterContentParams{
				ChapterID: ch.ID,
				LocalPath: sql.NullString{String: filepath.Join(chapDir, f), Valid: true},
			}); err != nil {
				return created, linked, err
			}
			linked++
		}
	case contenttype.Anime:
		if f := firstMatch(files, videoExts); f != "" {
			if err := w.q.UpsertAnimeEpisodeStream(ctx, sqlcgen.UpsertAnimeEpisodeStreamParams{
				ChapterID: ch.ID,
				StreamUrl: sql.NullString{},
				LocalPath: sql.NullString{String: filepath.Join(chapDir, f), Valid: true},
			}); err != nil {
				return created, linked, err
			}
			linked++
		}
	}
	return created, linked, nil
}

func (s *Scanner) upsertMedia(ctx context.Context, externalID, ct, title, cover string) (sqlcgen.Medium, error) {
	var coverArg sql.NullString
	if cover != "" {
		coverArg = sql.NullString{String: cover, Valid: true}
	}
	existing, err := s.q.GetLocalMediaByExternalID(ctx, externalID)
	if err == sql.ErrNoRows {
		created, err := s.q.CreateLocalMedia(ctx, sqlcgen.CreateLocalMediaParams{
			ExternalID:     externalID,
			ContentType:    ct,
			Title:          title,
			CoverLocalPath: coverArg,
		})
		if err != nil {
			return created, err
		}
		if _, err := titles.EnsureLocalSource(ctx, s.q, created); err != nil {
			return created, fmt.Errorf("local source of media %d: %w", created.ID, err)
		}
		if s.enricher != nil {
			s.maybeEnrich(created.ID)
		}
		return created, nil
	}
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return s.q.UpdateLocalMedia(ctx, sqlcgen.UpdateLocalMediaParams{
		Title:          title,
		CoverLocalPath: coverArg,
		ID:             existing.ID,
	})
}

func (s *Scanner) maybeEnrich(mediaID int64) {
	anilistrl.Go(30*time.Second, func(ctx context.Context) {
		if err := s.enricher.AutoEnrich(ctx, mediaID); err != nil {
			log.Printf("localsource: metadata auto-enrich for media %d: %v", mediaID, err)
		}
	})
}

type pruner struct {
	root     string
	archives map[string]archiveState
}

type archiveState struct {
	names map[string]bool
	gone  bool // the archive itself is missing
	err   error
}

func newPruner(root string) *pruner {
	return &pruner{root: filepath.Clean(root), archives: map[string]archiveState{}}
}

func (p *pruner) inRoot(path string) bool {
	rel, err := filepath.Rel(p.root, filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (p *pruner) gone(path string) bool {
	if path == "" {
		return false
	}
	if archivePath, entryName, ok := ParseZipPagePath(path); ok {
		if !p.inRoot(archivePath) {
			return false
		}
		st, cached := p.archives[archivePath]
		if !cached {
			if _, err := os.Stat(archivePath); err != nil {
				st = archiveState{gone: os.IsNotExist(err), err: err}
			} else {
				st.names, st.err = archiveEntryNames(archivePath)
			}
			p.archives[archivePath] = st
		}
		if st.gone {
			return true
		}
		return st.err == nil && !st.names[entryName]
	}
	if docxPath, ok := ParseDocxBookPath(path); ok {
		path = docxPath
	}
	if !p.inRoot(path) {
		return false
	}
	_, err := os.Stat(path)
	return err != nil && os.IsNotExist(err)
}

func (s *Scanner) prune(ctx context.Context) (int, error) {
	n := 0
	root := s.LocalDir()
	// A missing root is likely an unmounted drive; don't prune every row.
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return 0, nil
	}
	p := newPruner(root)

	if stamps, err := s.q.ListLocalTitleStampPaths(ctx); err == nil {
		for _, path := range stamps {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				_ = s.q.DeleteLocalTitleStamp(ctx, path)
			}
		}
	}

	pages, err := s.q.ListAllMangaPagePaths(ctx)
	if err != nil {
		return n, err
	}
	for _, r := range pages {
		if !p.gone(r.LocalPath.String) {
			continue
		}
		if err := s.q.DeleteMangaPage(ctx, sqlcgen.DeleteMangaPageParams{
			ChapterID: r.ChapterID, PageNumber: r.PageNumber,
		}); err != nil {
			return n, err
		}
		n++
	}

	novels, err := s.q.ListAllNovelContentPaths(ctx)
	if err != nil {
		return n, err
	}
	for _, r := range novels {
		if !p.gone(r.LocalPath.String) {
			continue
		}
		if err := s.q.DeleteNovelChapterContent(ctx, r.ChapterID); err != nil {
			return n, err
		}
		n++
	}

	streams, err := s.q.ListAllEpisodeStreamPaths(ctx)
	if err != nil {
		return n, err
	}
	for _, r := range streams {
		if !p.gone(r.LocalPath.String) {
			continue
		}
		if err := s.q.DeleteAnimeEpisodeStream(ctx, r.ChapterID); err != nil {
			return n, err
		}
		n++
	}

	return n, nil
}

var coverFilenames = []string{"cover.jpg", "cover.jpeg", "cover.png", "cover.webp", "cover.avif"}

func findCover(dir string) string {
	for _, name := range coverFilenames {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func isCoverFilename(name string) bool {
	lower := strings.ToLower(name)
	for _, c := range coverFilenames {
		if lower == c {
			return true
		}
	}
	return false
}

func firstMatch(files []string, exts map[string]bool) string {
	for _, f := range files {
		if exts[strings.ToLower(filepath.Ext(f))] {
			return f
		}
	}
	return ""
}

func parseLeadingNumber(s string) float64 {
	start := -1
	for i, r := range s {
		if unicode.IsDigit(r) {
			start = i
			break
		}
	}
	if start < 0 {
		return -1
	}
	end := start
	seenDot := false
	for end < len(s) {
		c := s[end]
		if c >= '0' && c <= '9' {
			end++
			continue
		}
		if c == '.' && !seenDot && end+1 < len(s) && s[end+1] >= '0' && s[end+1] <= '9' {
			seenDot = true
			end++
			continue
		}
		break
	}
	v, err := strconv.ParseFloat(s[start:end], 64)
	if err != nil {
		return -1
	}
	return v
}

type naturalSort []string

func (n naturalSort) Len() int      { return len(n) }
func (n naturalSort) Swap(i, j int) { n[i], n[j] = n[j], n[i] }
func (n naturalSort) Less(i, j int) bool {
	a, b := n[i], n[j]
	for len(a) > 0 && len(b) > 0 {
		ad, bd := a[0] >= '0' && a[0] <= '9', b[0] >= '0' && b[0] <= '9'
		if ad && bd {
			ai, an := leadingDigits(a)
			bi, bn := leadingDigits(b)
			if ai != bi {
				return ai < bi
			}
			a, b = an, bn
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func leadingDigits(s string) (int64, string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	v, _ := strconv.ParseInt(s[:i], 10, 64)
	return v, s[i:]
}

// titleStamp sums up a title's chapter files and chapter folders' files by name, size and mtime; "" if one can't be read.
func titleStamp(dir string, names []string) string {
	h := fnv.New64a()
	for _, n := range names {
		path := filepath.Join(dir, n)
		fi, err := os.Stat(path)
		if err != nil {
			return ""
		}
		fmt.Fprintf(h, "%s|%d|%d\n", n, fi.Size(), fi.ModTime().UnixNano())
		if !fi.IsDir() {
			continue
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return ""
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				return ""
			}
			fmt.Fprintf(h, " %s|%d|%d\n", e.Name(), info.Size(), info.ModTime().UnixNano())
		}
	}
	return strconv.FormatUint(h.Sum64(), 16)
}
