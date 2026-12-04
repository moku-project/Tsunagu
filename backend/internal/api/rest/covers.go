package rest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/image"
	"tsunagu/backend/internal/netguard"
	"tsunagu/backend/internal/sandbox"
)

type CoverProxyHandler struct {
	Q             *sqlcgen.Queries
	CoverCacheDir string
	Sc            *sandbox.SupervisedClient
}

func (h *CoverProxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/proxy/cover/"), "/")
	if idStr == "" {
		http.Error(w, "expected /proxy/cover/{libraryEntryId}", http.StatusBadRequest)
		return
	}

	entryID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid library entry id", http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	// "original" skips cover_override so the picker can show and restore the source's cover; it shares the entry id, so it needs its own cache slot.
	original := r.URL.Query().Get("source") == "original"

	entry, err := h.Q.GetMedia(ctx, entryID)
	if err != nil {
		http.Error(w, "library entry not found", http.StatusNotFound)
		return
	}

	if !original && entry.CoverLocalPath.Valid && entry.CoverLocalPath.String != "" {
		if data, ct, ok := readCachedCover(entry.CoverLocalPath.String); ok {
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			_, _ = w.Write(data)
			return
		}
	}

	var candidates []string
	if !original && entry.CoverOverride.Valid && entry.CoverOverride.String != "" {
		candidates = append(candidates, entry.CoverOverride.String)
	}
	if entry.CoverPath.Valid && entry.CoverPath.String != "" {
		candidates = append(candidates, entry.CoverPath.String)
	}
	if mc, err := h.Q.GetMediaMetadataCover(ctx, entryID); err == nil && mc != "" {
		candidates = append(candidates, mc)
	}
	if len(candidates) == 0 {
		http.Error(w, "no cover available for this entry", http.StatusNotFound)
		return
	}

	destName := strconv.FormatInt(entryID, 10)
	if original {
		destName += "-original"
	}
	var localPath string
	var fetchErr error
	for _, u := range candidates {
		if localPath, fetchErr = image.DownloadToFile(u, h.CoverCacheDir, destName); fetchErr == nil {
			break
		}
	}
	// direct fetch skips the extension, so Cloudflare-gated covers always fail it
	if localPath == "" && h.Sc != nil && entry.ExtensionID.Valid {
		if ext, extErr := h.Q.GetExtension(ctx, entry.ExtensionID.Int64); extErr == nil {
			for _, u := range candidates {
				p, sbErr := h.fetchViaSandbox(ctx, ext.PackageName, u, destName)
				if sbErr == nil {
					localPath = p
					break
				}
				fetchErr = fmt.Errorf("%v; via extension: %w", fetchErr, sbErr)
			}
		}
	}
	if localPath == "" {
		log.Printf("cover %d: %v", entryID, fetchErr)
		http.Error(w, "fetching cover failed", http.StatusBadGateway)
		return
	}

	if !original {
		_ = h.Q.UpdateMediaCoverLocalPath(ctx, sqlcgen.UpdateMediaCoverLocalPathParams{
			ID:             entryID,
			CoverLocalPath: sql.NullString{String: localPath, Valid: true},
		})
	}

	data, ct, ok := readCachedCover(localPath)
	if !ok {
		http.Error(w, "reading fetched cover failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func (h *CoverProxyHandler) fetchViaSandbox(ctx context.Context, packageName, url, destName string) (string, error) {
	client, err := h.Sc.Ensure(ctx)
	if err != nil {
		return "", err
	}
	img, err := client.GetImageBytes(ctx, packageName, url)
	if err != nil {
		return "", err
	}
	return image.SaveBytesToFile(img.GetData(), img.GetContentType(), h.CoverCacheDir, destName)
}

// RemoteCoverProxyHandler fetches and caches images by URL. The cache used
// to be written on every request and never read or cleaned, so it only grew;
// now a copy younger than remoteImageFresh is served as is, and copies are
// deleted remoteImageMaxAge after they were last fetched.
type RemoteCoverProxyHandler struct {
	CoverCacheDir string

	pruneMu   sync.Mutex
	lastPrune time.Time
}

const (
	remoteImageFresh  = 7 * 24 * time.Hour
	remoteImageMaxAge = 30 * 24 * time.Hour
)

// maybePrune cleans the cache in the background at most once an hour.
func (h *RemoteCoverProxyHandler) maybePrune() {
	h.pruneMu.Lock()
	defer h.pruneMu.Unlock()
	if time.Since(h.lastPrune) < time.Hour {
		return
	}
	h.lastPrune = time.Now()
	go func() {
		if n, err := image.PruneDir(h.CoverCacheDir, remoteImageMaxAge); err != nil {
			log.Printf("image cache: prune: %v", err)
		} else if n > 0 {
			log.Printf("image cache: removed %d images not fetched in %s", n, remoteImageMaxAge)
		}
	}()
}

func (h *RemoteCoverProxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	for _, pre := range []string{"/proxy/cover/remote/", "/proxy/img/"} {
		p = strings.TrimPrefix(p, pre)
	}
	encoded := strings.TrimSuffix(p, "/")
	if encoded == "" {
		http.Error(w, "expected /proxy/img/{base64Url}", http.StatusBadRequest)
		return
	}

	raw, err := base64.URLEncoding.DecodeString(encoded)
	if err != nil {
		http.Error(w, "invalid encoded url", http.StatusBadRequest)
		return
	}
	upstreamURL := string(raw)

	if _, ok := publicHTTPURL(upstreamURL); !ok {
		http.Error(w, "image url rejected", http.StatusBadRequest)
		return
	}

	// Hashed to stay under the 255-byte file name limit.
	sum := sha256.Sum256([]byte(upstreamURL))
	destName := hex.EncodeToString(sum[:])
	h.maybePrune()
	localPath, fresh := image.Cached(h.CoverCacheDir, destName, remoteImageFresh)
	if !fresh {
		var err error
		localPath, err = image.DownloadToFileWith(publicImageClient, upstreamURL, h.CoverCacheDir, destName)
		if err != nil {
			// A stale copy beats nothing when the source is down.
			if stale, ok := image.Cached(h.CoverCacheDir, destName, remoteImageMaxAge); ok {
				localPath = stale
			} else {
				http.Error(w, "fetching cover failed", http.StatusBadGateway)
				return
			}
		}
	}

	data, ct, ok := readCachedCover(localPath)
	if !ok {
		http.Error(w, "reading fetched cover failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func readCachedCover(path string) ([]byte, string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, "", false
	}
	if image.IsWebPage(b) {
		return nil, "", false
	}
	var contentType string
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		contentType = "image/png"
	case ".webp":
		contentType = "image/webp"
	case ".gif":
		contentType = "image/gif"
	default:
		contentType = "image/jpeg"
	}
	return b, contentType, true
}

// publicImageClient fetches /proxy/img targets, which any caller can name.
var publicImageClient = &http.Client{Timeout: 15 * time.Second, Transport: netguard.Transport(nil)}
