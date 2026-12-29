package rest

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

func hlsContentCheck(ctx context.Context, rawURL string, headers map[string]string, depth int) error {
	u, ok := streamHTTPURL(rawURL)
	if !ok {
		return fmt.Errorf("stream url rejected: %q", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	applyUpstreamHeaders(req, headers)
	resp, err := proxyClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("stream URL returned HTTP %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var nested []string
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		abs := resolveRef(resp.Request.URL, line)
		if strings.Contains(strings.ToLower(abs), ".m3u8") {
			nested = append(nested, abs)
			continue
		}
		if !isAdSegment(abs) {
			return nil
		}
	}
	if depth > 0 {
		for _, n := range nested {
			if hlsContentCheck(ctx, n, headers, depth-1) == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("stream has no playable segments (ads only) -- try another source")
}

func (h *ContentHandler) serveHLS(w http.ResponseWriter, r *http.Request, chapterID int64) {
	raw, err := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("u"))
	if err != nil {
		http.Error(w, "bad hls target", http.StatusBadRequest)
		return
	}
	tgt, ok := streamHTTPURL(string(raw))
	if !ok {
		http.Error(w, "hls target rejected", http.StatusBadRequest)
		return
	}
	var headers map[string]string
	if hp := r.URL.Query().Get("h"); hp != "" {
		if hj, derr := base64.RawURLEncoding.DecodeString(hp); derr == nil {
			_ = json.Unmarshal(hj, &headers)
		}
	}
	h.streamHLS(w, r, tgt, headers, chapterID)
}

func (h *ContentHandler) invalidateResolveFor(ctx context.Context, chapterID int64) {
	if dctx, err := h.serving().Current(ctx, chapterID); err == nil {
		h.Sr.Invalidate(dctx.ExtensionPackageName, dctx.SourceEntryID, dctx.SourceChapterID)
	}
}

func (h *ContentHandler) streamHLS(w http.ResponseWriter, r *http.Request, target *url.URL, headers map[string]string, chapterID int64) {
	isRanged := r.Header.Get("Range") != ""
	looksSegment := !strings.Contains(strings.ToLower(target.Path), ".m3u8")
	if looksSegment && !isRanged {
		if b, ct, ok := streamSegments.get(target.String()); ok {
			writeCachedSegment(w, b, ct)
			return
		}
	}

	up, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target.String(), nil)
	if err != nil {
		http.Error(w, "bad hls url", http.StatusBadGateway)
		return
	}
	applyUpstreamHeaders(up, headers)
	if rng := r.Header.Get("Range"); rng != "" {
		up.Header.Set("Range", rng)
	}

	resp, err := proxyClient.Do(up)
	if err != nil {
		http.Error(w, "hls upstream fetch failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		log.Printf("hls upstream %d for %s (referer=%q ua=%q)",
			resp.StatusCode, target.String(), up.Header.Get("Referer"), up.Header.Get("User-Agent"))
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
			h.invalidateResolveFor(r.Context(), chapterID)
		}
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	// Some hosts disguise playlists as images, so they're known by their header too.
	peek := bufio.NewReader(resp.Body)
	head, _ := peek.Peek(7)
	resp.Body = struct {
		io.Reader
		io.Closer
	}{peek, resp.Body}
	if strings.Contains(ct, "mpegurl") || strings.Contains(strings.ToLower(target.Path), ".m3u8") || string(head) == "#EXTM3U" {
		if resp.StatusCode >= 400 {
			http.Error(w, fmt.Sprintf("hls upstream returned %d", resp.StatusCode), http.StatusBadGateway)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(rewriteHLSPlaylist(body, resp.Request.URL, encodeHeaderParam(headers)))
		return
	}

	if resp.StatusCode == http.StatusOK && !isRanged && strings.HasPrefix(ct, "image/") {
		unwrapDisguisedSegment(resp)
	}

	h.writeSegment(w, r, target.String(), resp)
}

const (
	tsPacketSize    = 188
	tsSyncByte      = 0x47
	tsSyncScanLimit = 64 << 10
)

// Some hosts prefix TS segments with a PNG, which players reject.
func unwrapDisguisedSegment(resp *http.Response) {
	br := bufio.NewReaderSize(resp.Body, tsSyncScanLimit+3*tsPacketSize)
	head, _ := br.Peek(tsSyncScanLimit + 3*tsPacketSize)
	resp.Body = struct {
		io.Reader
		io.Closer
	}{br, resp.Body}

	off := tsStart(head)
	if off < 0 {
		return
	}
	_, _ = br.Discard(off)
	resp.Header.Set("Content-Type", "video/mp2t")
	if resp.ContentLength >= 0 {
		resp.ContentLength -= int64(off)
		resp.Header.Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
}

func tsStart(data []byte) int {
	for i := 0; i < tsSyncScanLimit && i+2*tsPacketSize < len(data); i++ {
		if data[i] == tsSyncByte && data[i+tsPacketSize] == tsSyncByte && data[i+2*tsPacketSize] == tsSyncByte {
			return i
		}
	}
	return -1
}

func (h *ContentHandler) writeSegment(w http.ResponseWriter, r *http.Request, key string, resp *http.Response) {
	respCT := resp.Header.Get("Content-Type")
	cacheable := resp.StatusCode == http.StatusOK && r.Header.Get("Range") == "" && resp.ContentLength <= segCacheMaxObject

	for _, hk := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(hk); v != "" {
			w.Header().Set(hk, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)

	// The cache limit caps retained memory, never the response body.
	controller := http.NewResponseController(w)
	var cached []byte
	var delivered int64
	buffer := make([]byte, 32<<10)
	for {
		n, readErr := resp.Body.Read(buffer)
		if n > 0 {
			written, writeErr := w.Write(buffer[:n])
			delivered += int64(written)
			if writeErr != nil || written != n {
				panic(http.ErrAbortHandler)
			}
			if err := controller.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
				panic(http.ErrAbortHandler)
			}
			if cacheable {
				if len(cached)+n <= segCacheMaxObject {
					cached = append(cached, buffer[:n]...)
				} else {
					cacheable = false
					cached = nil
				}
			}
		}
		if readErr == io.EOF {
			if resp.ContentLength >= 0 && delivered != resp.ContentLength {
				panic(http.ErrAbortHandler)
			}
			if cacheable {
				streamSegments.put(key, cached, respCT)
			}
			return
		}
		if readErr != nil {
			// A cut-off upstream must not look complete or be cached; aborting lets the player retry.
			panic(http.ErrAbortHandler)
		}
	}
}

func writeCachedSegment(w http.ResponseWriter, data []byte, ct string) {
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

const segCacheMaxObject = 24 << 20

var streamSegments = newSegCache(DefaultStreamCacheBytes, streamSegmentIdle)

var hlsURIAttr = regexp.MustCompile(`URI="([^"]*)"`)

var adSegmentHosts = []string{
	"ibyteimg.com", "ad-site-i18n", "/ads/", "/adserver",
	"doubleclick", "googlesyndication", "2mdn.net", "adsafeprotected", "imasdk",
}

func isAdSegment(uri string) bool {
	l := strings.ToLower(uri)
	for _, s := range adSegmentHosts {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

func perSegmentTag(t string) bool {
	return strings.HasPrefix(t, "#EXTINF") ||
		strings.HasPrefix(t, "#EXT-X-DISCONTINUITY") ||
		strings.HasPrefix(t, "#EXT-X-PROGRAM-DATE-TIME") ||
		strings.HasPrefix(t, "#EXT-X-BYTERANGE")
}

// hasContentSegments reports whether any segment survives the ad filter; some hosts serve whole episodes from ad CDNs.
func hasContentSegments(body []byte, base *url.URL) bool {
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !isAdSegment(resolveRef(base, trimmed)) {
			return true
		}
	}
	return false
}

func rewriteHLSPlaylist(body []byte, base *url.URL, hdrParam string) []byte {
	filterAds := hasContentSegments(body, base)
	out := make([]byte, 0, len(body)+len(body)/3)
	var pending []string
	flush := func() {
		for _, p := range pending {
			out = append(out, p...)
			out = append(out, '\n')
		}
		pending = pending[:0]
	}
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			flush()
			out = append(out, line...)
			out = append(out, '\n')
		case strings.HasPrefix(trimmed, "#"):
			if m := hlsURIAttr.FindStringSubmatchIndex(line); m != nil && m[2] != m[3] {
				abs := resolveRef(base, line[m[2]:m[3]])
				flush()
				out = append(out, line[:m[2]]...)
				out = append(out, proxiedRef(abs, hdrParam)...)
				out = append(out, line[m[3]:]...)
				out = append(out, '\n')
			} else if perSegmentTag(trimmed) {
				pending = append(pending, line)
			} else {
				flush()
				out = append(out, line...)
				out = append(out, '\n')
			}
		default:
			abs := resolveRef(base, trimmed)
			if filterAds && isAdSegment(abs) {
				pending = pending[:0]
				continue
			}
			flush()
			out = append(out, proxiedRef(abs, hdrParam)...)
			out = append(out, '\n')
		}
	}
	flush()
	return out
}

func resolveRef(base *url.URL, ref string) string {
	if base == nil {
		return ref
	}
	if !strings.Contains(ref, "://") && !strings.HasPrefix(ref, "/") &&
		!strings.Contains(ref, "../") && !strings.Contains(ref, "./") {
		bp := base.Path
		if i := strings.LastIndexByte(bp, '/'); i >= 0 {
			bp = bp[:i+1]
		} else {
			bp = "/"
		}
		return base.Scheme + "://" + base.Host + bp + ref
	}
	if u, err := url.Parse(ref); err == nil {
		return base.ResolveReference(u).String()
	}
	return ref
}

func proxiedRef(abs, hdrParam string) string {
	u := base64.RawURLEncoding.EncodeToString([]byte(abs))
	if hdrParam == "" {
		return "hls?u=" + u
	}
	return "hls?u=" + u + "&h=" + hdrParam
}
