package rest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/image"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
	"tsunagu/backend/internal/streamresolve"
	"tsunagu/backend/internal/titles"
)

type ContentHandler struct {
	Q  *sqlcgen.Queries
	Sc *sandbox.SupervisedClient
	Sr *streamresolve.Resolver
	// Serving picks which of a title's sources serves a chapter, falling back when one can't.
	Serving *titles.Serving
}

func (h *ContentHandler) serving() *titles.Serving {
	if h.Serving == nil {
		return titles.NewServing(h.Q)
	}
	return h.Serving
}

func (h *ContentHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/content/")
	parts := strings.SplitN(path, "/", 4)
	if len(parts) < 3 {
		http.Error(w, "expected /content/{mediaId}/{chapterId}/(pages/{n}|video|text)", http.StatusBadRequest)
		return
	}

	mediaID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		http.Error(w, "invalid media id", http.StatusBadRequest)
		return
	}
	chapterID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		http.Error(w, "invalid chapter id", http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	ch, err := h.Q.GetChapter(ctx, chapterID)
	if err != nil {
		http.Error(w, "chapter not found", http.StatusNotFound)
		return
	}
	if ch.MediaID != mediaID {
		http.Error(w, fmt.Sprintf("chapter %d does not belong to media %d", chapterID, mediaID), http.StatusNotFound)
		return
	}

	switch parts[2] {
	case "pages":
		if len(parts) != 4 {
			http.Error(w, "expected /content/{mediaId}/{chapterId}/pages/{pageNumber}", http.StatusBadRequest)
			return
		}
		pageNumber, err := strconv.Atoi(parts[3])
		if err != nil || pageNumber < 1 {
			http.Error(w, "invalid page number", http.StatusBadRequest)
			return
		}
		h.servePage(w, r, chapterID, pageNumber)
	case "prefetch":
		h.prefetchChapter(w, r, chapterID)
	case "video":
		switch {
		case len(parts) == 4 && parts[3] == "probe":
			h.probeVideo(w, r, chapterID)
		case len(parts) == 4 && parts[3] == "events":
			h.videoEvents(w, r, chapterID)
		default:
			h.serveVideo(w, r, chapterID)
		}
	case "hls":
		h.serveHLS(w, r, chapterID)
	case "dash":
		if len(parts) < 4 {
			http.Error(w, "bad dash path", http.StatusBadRequest)
			return
		}
		h.serveDASH(w, r, parts[3], chapterID)
	case "subtitle":
		h.serveSubtitle(w, r, chapterID)
	case "text":
		h.serveText(w, r, chapterID)
	case "pdf":
		h.servePdf(w, r, chapterID)
	case "docx":
		h.serveDocx(w, r, chapterID)
	default:
		http.Error(w, "unknown content type", http.StatusNotFound)
	}
}

func (h *ContentHandler) servePdf(w http.ResponseWriter, r *http.Request, chapterID int64) {
	rows, err := h.Q.ListMangaPages(r.Context(), chapterID)
	if err != nil {
		http.Error(w, "chapter not found", http.StatusNotFound)
		return
	}
	for _, row := range rows {
		if !row.LocalPath.Valid {
			continue
		}
		archivePath, _, ok := localsource.ParseZipPagePath(row.LocalPath.String)
		if !ok || strings.ToLower(filepath.Ext(archivePath)) != ".pdf" {
			continue
		}
		if _, statErr := os.Stat(archivePath); statErr != nil {
			continue
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		http.ServeFile(w, r, archivePath)
		return
	}
	http.Error(w, "pdf not found", http.StatusNotFound)
}

func (h *ContentHandler) serveDocx(w http.ResponseWriter, r *http.Request, chapterID int64) {
	row, err := h.Q.GetNovelChapterContent(r.Context(), chapterID)
	if err != nil || !row.LocalPath.Valid {
		http.Error(w, "docx not found", http.StatusNotFound)
		return
	}
	docxPath, ok := localsource.ParseDocxBookPath(row.LocalPath.String)
	if !ok {
		http.Error(w, "not a docx chapter", http.StatusNotFound)
		return
	}
	if _, statErr := os.Stat(docxPath); statErr != nil {
		http.Error(w, "docx not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeFile(w, r, docxPath)
}

func (h *ContentHandler) servePage(w http.ResponseWriter, r *http.Request, chapterID int64, pageNumber int) {
	ctx := r.Context()

	rows, err := h.Q.ListMangaPages(ctx, chapterID)
	if err == nil {
		// A downloaded chapter is read from disk, but the next one may not be downloaded.
		if len(rows) > 0 && pageNumber+readAhead > len(rows) {
			go h.warmNextChapter(chapterID, pageNumber+readAhead-len(rows))
		}
		for _, row := range rows {
			if int(row.PageNumber) != pageNumber || !row.LocalPath.Valid || row.LocalPath.String == "" {
				continue
			}
			if archivePath, entryName, ok := localsource.ParseZipPagePath(row.LocalPath.String); ok {
				if serveZipEntry(w, archivePath, entryName) {
					return
				}
				continue
			}
			if _, statErr := os.Stat(row.LocalPath.String); statErr == nil {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				http.ServeFile(w, r, row.LocalPath.String)
				return
			}
		}
	}

	if ct, err := h.Q.GetChapterContentType(ctx, chapterID); err != nil {
		http.Error(w, "chapter not found", http.StatusNotFound)
		return
	} else if ct != contenttype.Manga {
		http.Error(w, "page content only supports manga chapters", http.StatusBadRequest)
		return
	}

	client, err := h.Sc.Ensure(ctx)
	if err != nil {
		http.Error(w, "sandbox unavailable", http.StatusServiceUnavailable)
		return
	}

	urls, dctx, err := titles.Try(ctx, h.serving(), chapterID, func(f titles.Fetch) ([]string, error) {
		return client.GetPageURLs(ctx, f.ExtensionPackageName, f.SourceEntryID, f.SourceChapterID)
	})
	if errors.Is(err, titles.ErrNoSource) {
		http.Error(w, "chapter not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "fetching page list failed", http.StatusBadGateway)
		return
	}
	if pageNumber > len(urls) {
		http.Error(w, "page number out of range", http.StatusNotFound)
		return
	}

	if r.URL.Query().Has("fresh") {
		mangaImages.drop(mangaImageKey(dctx.ExtensionPackageName, urls[pageNumber-1]))
	}
	data, ct, err := fetchMangaImage(ctx, client, dctx.ExtensionPackageName, urls[pageNumber-1])
	if err != nil {
		http.Error(w, "fetching image failed", http.StatusBadGateway)
		return
	}

	end := pageNumber + readAhead
	prefetchMangaImages(client, dctx.ExtensionPackageName, urls[pageNumber:min(end, len(urls))])
	if end > len(urls) {
		go h.warmNextChapter(chapterID, end-len(urls))
	}

	if ct == "" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func (h *ContentHandler) prefetchChapter(w http.ResponseWriter, _ *http.Request, chapterID int64) {
	go h.warmChapter(chapterID, chapterPrefetchPages)
	w.WriteHeader(http.StatusNoContent)
}

// readAhead is how many pages past the one being read are fetched ahead of the reader.
const readAhead = 3

// chapterPrefetchPages is how many of a chapter's first pages the prefetch endpoint warms.
const chapterPrefetchPages = 6

// warmed records chapters whose next chapter was warmed, since every page request near the end asks again.
var warmed sync.Map // chapter id -> time.Time

const warmEvery = 10 * time.Minute

func sweepWarmed() {
	warmed.Range(func(k, v any) bool {
		if time.Since(v.(time.Time)) >= warmEvery {
			warmed.Delete(k)
		}
		return true
	})
}

// warmNextChapter warms the first pages of the chapter after chapterID, as the reader nears its end.
func (h *ContentHandler) warmNextChapter(chapterID int64, pages int) {
	if v, loaded := warmed.LoadOrStore(chapterID, time.Now()); loaded {
		if time.Since(v.(time.Time)) < warmEvery {
			return
		}
		warmed.Store(chapterID, time.Now())
	}
	next, err := h.Q.GetNextChapterID(context.Background(), chapterID)
	if err != nil {
		return
	}
	h.warmChapter(next, pages)
}

func (h *ContentHandler) warmChapter(chapterID int64, pages int) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if rows, err := h.Q.ListMangaPages(ctx, chapterID); err == nil {
		for _, row := range rows {
			if row.LocalPath.Valid && row.LocalPath.String != "" {
				return
			}
		}
	}
	if ct, err := h.Q.GetChapterContentType(ctx, chapterID); err != nil || ct != contenttype.Manga {
		return
	}
	client, err := h.Sc.Ensure(ctx)
	if err != nil {
		return
	}
	urls, dctx, err := titles.Try(ctx, h.serving(), chapterID, func(f titles.Fetch) ([]string, error) {
		return client.GetPageURLs(ctx, f.ExtensionPackageName, f.SourceEntryID, f.SourceChapterID)
	})
	if err != nil {
		return
	}
	prefetchMangaImages(client, dctx.ExtensionPackageName, urls[:min(pages, len(urls))])
}

func (h *ContentHandler) serveText(w http.ResponseWriter, r *http.Request, chapterID int64) {
	ctx := r.Context()

	if row, err := h.Q.GetNovelChapterContent(ctx, chapterID); err == nil && row.LocalPath.Valid && row.LocalPath.String != "" {
		if _, ok := localsource.ParseDocxBookPath(row.LocalPath.String); ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"docxSource":true}`))
			return
		}

		var data []byte
		var rerr error
		entryPath := row.LocalPath.String
		if archivePath, entryName, ok := localsource.ParseZipPagePath(row.LocalPath.String); ok {
			entryPath = entryName
			data, rerr = localsource.ReadArchiveEntry(archivePath, entryName)
		} else {
			data, rerr = os.ReadFile(row.LocalPath.String)
		}
		if rerr == nil {
			ct := textContentType(entryPath)
			if strings.HasPrefix(ct, "text/html") {
				data = []byte(sanitizeNovelHTML(string(data)))
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			_, _ = w.Write(data)
			return
		}
	}

	if ct, err := h.Q.GetChapterContentType(ctx, chapterID); err != nil {
		http.Error(w, "chapter not found", http.StatusNotFound)
		return
	} else if ct != contenttype.Novel {
		http.Error(w, "text content only supports novel chapters", http.StatusBadRequest)
		return
	}

	client, err := h.Sc.Ensure(ctx)
	if err != nil {
		http.Error(w, "sandbox unavailable", http.StatusServiceUnavailable)
		return
	}

	resp, _, err := titles.Try(ctx, h.serving(), chapterID, func(f titles.Fetch) (*sandboxv1.TextContent, error) {
		return client.GetChapterText(ctx, f.ExtensionPackageName, f.SourceEntryID, f.SourceChapterID)
	})
	if err != nil {
		http.Error(w, "fetching chapter text failed", http.StatusBadGateway)
		return
	}
	content := resp.GetContent()
	ct := "text/plain; charset=utf-8"
	if strings.EqualFold(resp.GetFormat(), "html") {
		ct = "text/html; charset=utf-8"
		content = sanitizeNovelHTML(content)
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(content))
}

func textContentType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html", ".htm", ".xhtml":
		return "text/html; charset=utf-8"
	default:
		return "text/plain; charset=utf-8"
	}
}

func serveZipEntry(w http.ResponseWriter, archivePath, entryName string) bool {
	return localsource.ServeArchiveEntry(w, func(name string, size int64) {
		w.Header().Set("Content-Type", image.ContentTypeFromName(name))
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}, archivePath, entryName)
}
