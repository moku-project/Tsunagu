package rest

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/netguard"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
	"tsunagu/backend/internal/titles"
)

func (h *ContentHandler) serveVideo(w http.ResponseWriter, r *http.Request, chapterID int64) {
	ctx := r.Context()

	if row, err := h.Q.GetAnimeEpisodeStream(ctx, chapterID); err == nil && row.LocalPath.Valid && row.LocalPath.String != "" {
		if _, statErr := os.Stat(row.LocalPath.String); statErr == nil {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFile(w, r, row.LocalPath.String)
			return
		}
	}

	if ct, err := h.Q.GetChapterContentType(ctx, chapterID); err != nil {
		http.Error(w, "chapter not found", http.StatusNotFound)
		return
	} else if ct != contenttype.Anime {
		http.Error(w, "video content only supports anime episodes", http.StatusBadRequest)
		return
	}

	info, _, err := titles.Try(ctx, h.serving(), chapterID, func(f titles.Fetch) (*sandboxv1.StreamInfo, error) {
		return h.Sr.Resolve(ctx, f.ExtensionPackageName, f.SourceEntryID, f.SourceChapterID)
	})
	if err != nil {
		http.Error(w, "resolving stream failed", http.StatusBadGateway)
		return
	}

	streamURL, headers := info.GetStreamUrl(), info.GetHeaders()
	if q := r.URL.Query().Get("quality"); q != "" {
		if src := pickVideoSource(info.GetSources(), q); src != nil {
			streamURL = src.GetUrl()
			if len(src.GetHeaders()) > 0 {
				headers = src.GetHeaders()
			}
		}
	}
	if streamURL == "" {
		log.Printf("serveVideo chapter=%d: source returned no stream url (sources=%d)", chapterID, len(info.GetSources()))
		http.Error(w, "source returned no stream url", http.StatusBadGateway)
		return
	}
	streamURL, headers = unwrapLocalProxyURL(streamURL, headers)

	if looksHLS(streamURL) {
		tgt, ok := streamHTTPURL(streamURL)
		if !ok {
			log.Printf("serveVideo chapter=%d: hls url rejected: %q", chapterID, streamURL)
			http.Error(w, "stream url rejected", http.StatusBadGateway)
			return
		}
		h.streamHLS(w, r, tgt, headers, chapterID)
		return
	}

	if looksDASH(streamURL) {
		tgt, ok := streamHTTPURL(streamURL)
		if !ok {
			log.Printf("serveVideo chapter=%d: dash url rejected: %q", chapterID, streamURL)
			http.Error(w, "stream url rejected", http.StatusBadGateway)
			return
		}
		h.streamDASHManifest(w, r, tgt, headers)
		return
	}

	up, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		http.Error(w, "bad stream url", http.StatusBadGateway)
		return
	}

	applyUpstreamHeaders(up, headers)
	if rng := r.Header.Get("Range"); rng != "" {
		up.Header.Set("Range", rng)
	}

	resp, err := proxyClient.Do(up)
	if err != nil {
		http.Error(w, "upstream stream fetch failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	// Resolve relative entries against the post-redirect URL.
	base := resp.Request.URL
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	// Some hosts label playlists text/plain or octet-stream; sniff so the player still gets a rewritten playlist.
	peek := bufio.NewReader(resp.Body)
	if head, _ := peek.Peek(7); string(head) == "#EXTM3U" {
		ct = "application/vnd.apple.mpegurl"
	}
	resp.Body = io.NopCloser(peek)
	switch {
	case strings.Contains(ct, "mpegurl"):
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(rewriteHLSPlaylist(body, base, encodeHeaderParam(headers)))
		return
	case strings.Contains(ct, "dash+xml"):
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		writeDASHManifest(w, r, rewriteDASHManifest(body, base, headers))
		return
	}

	for _, hk := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(hk); v != "" {
			w.Header().Set(hk, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func classifyStream(rawURL string) string {
	switch {
	case looksHLS(rawURL):
		return "hls"
	case looksDASH(rawURL):
		return "dash"
	default:
		return "progressive"
	}
}

// Uses GET: some hosts answer HEAD with a body, poisoning the pooled connection.
func verifyStreamURL(ctx context.Context, rawURL string, headers map[string]string) (int, string, error) {
	u, ok := streamHTTPURL(rawURL)
	if !ok {
		return 0, "", fmt.Errorf("stream url rejected: %q", rawURL)
	}

	lower := strings.ToLower(u.Path)
	isManifest := strings.Contains(lower, ".m3u8") || strings.Contains(lower, ".mpd")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, "", err
	}
	applyUpstreamHeaders(req, headers)
	if !isManifest {
		req.Header.Set("Range", "bytes=0-0")
	}
	resp, err := proxyClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return resp.StatusCode, "", fmt.Errorf("stream URL returned HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), nil
}

func isHLSContentType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "mpegurl")
}

type probeResult struct {
	OK          bool   `json:"ok"`
	Stage       string `json:"stage,omitempty"`
	StreamType  string `json:"streamType,omitempty"`
	Sources     int    `json:"sources"`
	Subtitles   int    `json:"subtitles"`
	AudioTracks int    `json:"audioTracks"`
	SkipMarkers int    `json:"skipMarkers"`
	Status      int    `json:"status,omitempty"`
	Error       string `json:"error,omitempty"`
	ElapsedMs   int64  `json:"elapsedMs"`
}

func (h *ContentHandler) probeVideo(w http.ResponseWriter, r *http.Request, chapterID int64) {
	start := time.Now()
	res := h.runProbe(r.Context(), chapterID, nil)
	res.ElapsedMs = time.Since(start).Milliseconds()

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !res.OK {
		w.WriteHeader(http.StatusBadGateway)
	}
	_ = json.NewEncoder(w).Encode(res)
}

func (h *ContentHandler) videoEvents(w http.ResponseWriter, r *http.Request, chapterID int64) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")

	start := time.Now()
	send := func(event string, payload any) {
		b, _ := json.Marshal(payload)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		flusher.Flush()
	}
	stage := func(name string, extra map[string]any) {
		m := map[string]any{"stage": name, "elapsedMs": time.Since(start).Milliseconds()}
		for k, v := range extra {
			m[k] = v
		}
		send("stage", m)
	}

	stage("resolving", nil)
	res := h.runProbe(r.Context(), chapterID, func(s string) {
		stage(s, nil)
	})
	res.ElapsedMs = time.Since(start).Milliseconds()
	if res.OK {
		send("ready", res)
	} else {
		send("error", map[string]any{
			"stage": res.Stage, "error": res.Error, "status": res.Status,
			"elapsedMs": res.ElapsedMs,
		})
	}
}

func (h *ContentHandler) runProbe(ctx context.Context, chapterID int64, onStage func(string)) probeResult {
	if ct, err := h.Q.GetChapterContentType(ctx, chapterID); err != nil {
		return probeResult{Stage: "resolve", Error: "chapter not found"}
	} else if ct != contenttype.Anime {
		return probeResult{Stage: "resolve", Error: "not an anime episode"}
	}

	if row, err := h.Q.GetAnimeEpisodeStream(ctx, chapterID); err == nil && row.LocalPath.Valid && row.LocalPath.String != "" {
		return probeResult{OK: true, StreamType: "file"}
	}

	info, dctx, err := titles.Try(ctx, h.serving(), chapterID, func(f titles.Fetch) (*sandboxv1.StreamInfo, error) {
		return h.Sr.Resolve(ctx, f.ExtensionPackageName, f.SourceEntryID, f.SourceChapterID)
	})
	if err != nil {
		return probeResult{Stage: "resolve", Error: err.Error()}
	}
	primaryURL, primaryHeaders := info.GetStreamUrl(), info.GetHeaders()

	// Extractors often return a broken primary URL, so fall back through the others.
	type streamCandidate struct {
		url     string
		headers map[string]string
	}
	var candidates []streamCandidate
	if primaryURL != "" {
		candidates = append(candidates, streamCandidate{primaryURL, primaryHeaders})
	}
	for _, s := range info.GetSources() {
		u := s.GetUrl()
		if u == "" || u == primaryURL {
			continue
		}
		hdr := primaryHeaders
		if len(s.GetHeaders()) > 0 {
			hdr = s.GetHeaders()
		}
		candidates = append(candidates, streamCandidate{u, hdr})
	}
	if len(candidates) == 0 {
		return probeResult{Stage: "resolve", Error: "source returned no stream url"}
	}

	if onStage != nil {
		onStage("verifying")
	}

	res := probeResult{
		Sources:     len(info.GetSources()),
		Subtitles:   len(info.GetSubtitles()),
		AudioTracks: len(info.GetAudioTracks()),
		SkipMarkers: len(info.GetTimestamps()),
	}

	var lastErr error
	var lastStatus int
	for i, c := range candidates {
		streamURL, headers := unwrapLocalProxyURL(c.url, c.headers)
		streamType := classifyStream(streamURL)

		status, ct, verr := verifyStreamURL(ctx, streamURL, headers)
		if verr != nil {
			lastErr, lastStatus = verr, status
			log.Printf("probeVideo chapter=%d: candidate %d/%d (%s) verify failed: status=%d %v url=%q",
				chapterID, i+1, len(candidates), streamType, status, verr, streamURL)
			continue
		}
		if streamType == "progressive" && isHLSContentType(ct) {
			streamType = "hls"
		}
		if streamType == "hls" {
			if cerr := hlsContentCheck(ctx, streamURL, headers, 2); cerr != nil {
				lastErr, lastStatus = cerr, status
				log.Printf("probeVideo chapter=%d: candidate %d/%d hls content check failed: %v url=%q",
					chapterID, i+1, len(candidates), cerr, streamURL)
				continue
			}
		}
		res.OK = true
		res.StreamType = streamType
		res.Status = status
		return res
	}

	h.Sr.Invalidate(dctx.ExtensionPackageName, dctx.SourceEntryID, dctx.SourceChapterID)
	res.Stage = "verify"
	res.Status = lastStatus
	if lastErr != nil {
		res.Error = lastErr.Error()
	}
	return res
}

const defaultBrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

func applyUpstreamHeaders(req *http.Request, headers map[string]string) {
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", defaultBrowserUA)
	}
	if req.Header.Get("Referer") == "" && req.URL != nil {
		req.Header.Set("Referer", req.URL.Scheme+"://"+req.URL.Host+"/")
	}
}

// proxyClient fetches client-named URLs; see netguard.
var proxyClient = &http.Client{Transport: netguard.Transport(streamLoopbackPort)}

func looksHLS(rawURL string) bool {
	u := strings.ToLower(rawURL)
	return strings.Contains(u, ".m3u8") || strings.Contains(u, ".m3u")
}

func looksDASH(rawURL string) bool {
	return strings.Contains(strings.ToLower(rawURL), ".mpd")
}

func pickVideoSource(sources []*sandboxv1.VideoSource, want string) *sandboxv1.VideoSource {
	want = strings.TrimSpace(want)
	for _, s := range sources {
		if strings.EqualFold(s.GetLabel(), want) {
			return s
		}
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(want), "p")); err == nil {
		for _, s := range sources {
			if int(s.GetResolution()) == n {
				return s
			}
		}
	}
	return nil
}

func encodeHeaderParam(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	j, err := json.Marshal(headers)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(j)
}

func decodeB64Any(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, fmt.Errorf("not base64: %q", s)
}

func unwrapLocalProxyURL(raw string, headers map[string]string) (string, map[string]string) {
	u, err := url.Parse(raw)
	if err != nil {
		return raw, headers
	}
	isProxy := strings.Contains(u.Path, "/proxy/")
	isM3u8 := u.Path == "/m3u8" || strings.HasSuffix(u.Path, "/m3u8")
	if !isProxy && !isM3u8 {
		return raw, headers
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1", "0.0.0.0":
	default:
		return raw, headers
	}
	q := u.Query()
	if isProxy {
		real, err := decodeB64Any(q.Get("url"))
		if err != nil || len(real) == 0 {
			return raw, headers
		}
		merged := map[string]string{}
		for k, v := range headers {
			merged[k] = v
		}
		if hb, err := decodeB64Any(q.Get("headers")); err == nil {
			for _, line := range strings.Split(string(hb), "\n") {
				if i := strings.IndexByte(line, ':'); i > 0 {
					merged[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+1:])
				}
			}
		}
		return string(real), merged
	}
	realStr := q.Get("url")
	if _, ok := publicHTTPURL(realStr); !ok {
		if b, err := decodeB64Any(q.Get("url")); err == nil && len(b) > 0 {
			realStr = string(b)
		}
	}
	if _, ok := publicHTTPURL(realStr); !ok {
		return raw, headers
	}
	merged := map[string]string{}
	for k, v := range headers {
		merged[k] = v
	}
	if v := q.Get("referer"); v != "" {
		merged["Referer"] = v
	}
	for _, key := range []string{"useragent", "user-agent", "userAgent"} {
		if v := q.Get(key); v != "" {
			merged["User-Agent"] = v
			break
		}
	}
	return realStr, merged
}

func publicHTTPURL(raw string) (*url.URL, bool) {
	raw = strings.TrimSpace(raw)

	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	} else if !strings.Contains(raw, "://") && !strings.HasPrefix(raw, "/") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, false
	}
	host := u.Hostname()
	if host == "" || strings.EqualFold(host, "localhost") {
		return nil, false
	}
	if ip := net.ParseIP(host); ip != nil {
		if netguard.Internal(ip) {
			return nil, false
		}
	}
	return u, true
}

var reservedLoopbackPorts = map[string]bool{"6007": true, "50051": true, "8191": true}

// streamLoopbackPort admits the ephemeral ports of in-sandbox HLS proxies.
func streamLoopbackPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1024 && !reservedLoopbackPorts[port]
}

// Admits loopback for extensions' in-sandbox HLS proxies; other ranges stay blocked.
func streamHTTPURL(raw string) (*url.URL, bool) {
	if u, ok := publicHTTPURL(raw); ok {
		return u, true
	}
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") && !strings.HasPrefix(raw, "//") {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, false
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() || !streamLoopbackPort(u.Port()) {
		return nil, false
	}
	return u, true
}
