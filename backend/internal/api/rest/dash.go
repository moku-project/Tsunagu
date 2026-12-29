package rest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

func dashSegmentBase(manifest *url.URL, headers map[string]string) string {
	dir := *manifest
	if i := strings.LastIndex(dir.Path, "/"); i >= 0 {
		dir.Path = dir.Path[:i+1]
	}
	dir.RawQuery, dir.Fragment = "", ""
	payload, _ := json.Marshal(struct {
		B string            `json:"b"`
		H map[string]string `json:"h,omitempty"`
	}{B: dir.String(), H: headers})
	return base64.RawURLEncoding.EncodeToString(payload)
}

var (
	dashBaseURLTag = regexp.MustCompile(`(?s)<BaseURL>\s*(https?://[^<]+?)\s*</BaseURL>`)
	dashMPDOpenTag = regexp.MustCompile(`<MPD\b[^>]*>`)
	dashURLAttr    = regexp.MustCompile(`\b(media|initialization|sourceURL|index)="(https?://[^"/?#]+)/?([^"]*)"`)
)

func rewriteDASHManifest(body []byte, manifest *url.URL, headers map[string]string) []byte {
	s := string(body)

	// An absolute segment URL ignores BaseURL, so it gets a proxied base of its own.
	s = dashURLAttr.ReplaceAllStringFunc(s, func(m string) string {
		g := dashURLAttr.FindStringSubmatch(m)
		root, err := url.Parse(g[2] + "/")
		if err != nil {
			return m
		}
		return g[1] + `="../` + dashSegmentBase(root, headers) + "/" + g[3] + `"`
	})

	s = dashBaseURLTag.ReplaceAllStringFunc(s, func(m string) string {
		abs := dashBaseURLTag.FindStringSubmatch(m)[1]
		u, err := url.Parse(strings.TrimSpace(abs))
		if err != nil {
			return m
		}
		return "<BaseURL>dash/" + dashSegmentBase(manifest.ResolveReference(u), headers) + "/</BaseURL>"
	})

	inject := "<BaseURL>dash/" + dashSegmentBase(manifest, headers) + "/</BaseURL>"
	if loc := dashMPDOpenTag.FindStringIndex(s); loc != nil {
		return []byte(s[:loc[1]] + inject + s[loc[1]:])
	}
	return []byte(inject + s)
}

func (h *ContentHandler) serveDASH(w http.ResponseWriter, r *http.Request, rest string, chapterID int64) {
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		http.Error(w, "bad dash path", http.StatusBadRequest)
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest[:slash])
	if err != nil {
		http.Error(w, "bad dash base", http.StatusBadRequest)
		return
	}
	var blob struct {
		B string            `json:"b"`
		H map[string]string `json:"h"`
	}
	if err := json.Unmarshal(raw, &blob); err != nil {
		http.Error(w, "bad dash base", http.StatusBadRequest)
		return
	}
	baseURL, err := url.Parse(blob.B)
	if err != nil {
		http.Error(w, "bad dash base", http.StatusBadRequest)
		return
	}
	seg, err := url.Parse(rest[slash+1:])
	if err != nil {
		http.Error(w, "bad dash segment", http.StatusBadRequest)
		return
	}
	// Signed segment URLs keep their token in the query.
	seg.RawQuery = r.URL.RawQuery
	tgt, ok := streamHTTPURL(baseURL.ResolveReference(seg).String())
	if !ok {
		http.Error(w, "dash target rejected", http.StatusBadRequest)
		return
	}

	if r.Header.Get("Range") == "" {
		if b, ct, ok := streamSegments.get(tgt.String()); ok {
			writeCachedSegment(w, b, ct)
			return
		}
	}

	up, err := http.NewRequestWithContext(r.Context(), http.MethodGet, tgt.String(), nil)
	if err != nil {
		http.Error(w, "bad dash url", http.StatusBadGateway)
		return
	}
	applyUpstreamHeaders(up, blob.H)
	if rng := r.Header.Get("Range"); rng != "" {
		up.Header.Set("Range", rng)
	}
	resp, err := proxyClient.Do(up)
	if err != nil {
		http.Error(w, "dash upstream fetch failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
		log.Printf("dash upstream %d for %s", resp.StatusCode, tgt.String())
		h.invalidateResolveFor(r.Context(), chapterID)
	}
	h.writeSegment(w, r, tgt.String(), resp)
}

func (h *ContentHandler) streamDASHManifest(w http.ResponseWriter, r *http.Request, target *url.URL, headers map[string]string) {
	up, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target.String(), nil)
	if err != nil {
		http.Error(w, "bad dash url", http.StatusBadGateway)
		return
	}
	applyUpstreamHeaders(up, headers)
	resp, err := proxyClient.Do(up)
	if err != nil {
		http.Error(w, "dash manifest fetch failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		http.Error(w, fmt.Sprintf("dash manifest upstream returned %d", resp.StatusCode), http.StatusBadGateway)
		return
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	writeDASHManifest(w, r, rewriteDASHManifest(body, resp.Request.URL, headers))
}

// writeDASHManifest serves the proxied manifest, or HLS playlists built from it when the player asks for format=hls.
func writeDASHManifest(w http.ResponseWriter, r *http.Request, manifest []byte) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("format") == "hls" {
		playlist, err := dashToHLS(manifest, r.URL.Query().Get("rep"), r.URL)
		if err == nil {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write(playlist)
			return
		}
		log.Printf("dash to hls: %v", err)
	}
	w.Header().Set("Content-Type", "application/dash+xml")
	_, _ = w.Write(manifest)
}
