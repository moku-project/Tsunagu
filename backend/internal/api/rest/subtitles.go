package rest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

func (h *ContentHandler) serveSubtitle(w http.ResponseWriter, r *http.Request, chapterID int64) {
	raw, err := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("u"))
	if err != nil {
		http.Error(w, "bad subtitle target", http.StatusBadRequest)
		return
	}
	tgt, ok := publicHTTPURL(string(raw))
	if !ok {
		http.Error(w, "subtitle target rejected", http.StatusBadRequest)
		return
	}
	var headers map[string]string
	if hp := r.URL.Query().Get("h"); hp != "" {
		if hj, derr := base64.RawURLEncoding.DecodeString(hp); derr == nil {
			_ = json.Unmarshal(hj, &headers)
		}
	}

	// Without the video's headers, the extension's client is the better bet.
	var body []byte
	ok = false
	if len(headers) > 0 {
		body, ok = h.fetchSubtitleDirect(r.Context(), tgt, headers)
	}
	if !ok {
		body, ok = h.fetchSubtitleViaSandbox(r.Context(), chapterID, tgt.String())
	}
	if !ok && len(headers) == 0 {
		body, ok = h.fetchSubtitleDirect(r.Context(), tgt, nil)
	}
	if !ok {
		http.Error(w, "subtitle fetch failed", http.StatusBadGateway)
		return
	}

	head := strings.ToLower(strings.TrimLeft(strings.TrimPrefix(string(body), "\ufeff"), " \t\r\n"))
	ext := strings.ToLower(path.Ext(tgt.Path))
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case strings.HasPrefix(head, "[script info]") || ext == ".ass" || ext == ".ssa":
		w.Header().Set("X-Subtitle-Format", "ass")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(body)
	case strings.HasPrefix(head, "webvtt"):
		w.Header().Set("X-Subtitle-Format", "vtt")
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		_, _ = w.Write(body)
	case ext == ".srt" || srtHeader.Match(body):
		w.Header().Set("X-Subtitle-Format", "srt")
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		_, _ = w.Write(srtToVTT(body))
	default:

		w.Header().Set("X-Subtitle-Format", "vtt")
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		if !strings.HasPrefix(head, "webvtt") {
			_, _ = w.Write([]byte("WEBVTT\n\n"))
		}
		_, _ = w.Write(body)
	}
}

func (h *ContentHandler) fetchSubtitleViaSandbox(ctx context.Context, chapterID int64, subURL string) ([]byte, bool) {
	dctx, err := h.serving().Current(ctx, chapterID)
	if err != nil || dctx.ExtensionPackageName == "" {
		return nil, false
	}
	client, err := h.Sc.Ensure(ctx)
	if err != nil {
		return nil, false
	}
	img, err := client.GetImageBytes(ctx, dctx.ExtensionPackageName, subURL)
	if err != nil || len(img.GetData()) == 0 {
		log.Printf("serveSubtitle: sandbox fetch failed for %s: %v", subURL, err)
		return nil, false
	}
	return img.GetData(), true
}

func (h *ContentHandler) fetchSubtitleDirect(ctx context.Context, tgt *url.URL, passthrough map[string]string) ([]byte, bool) {
	origin := tgt.Scheme + "://" + tgt.Host
	attempts := []map[string]string{
		{"User-Agent": defaultBrowserUA},
		{"User-Agent": defaultBrowserUA, "Referer": origin + "/", "Origin": origin},
	}
	if len(passthrough) > 0 {
		attempts = append([]map[string]string{passthrough}, attempts...)
	}
	for i, hdr := range attempts {
		up, err := http.NewRequestWithContext(ctx, http.MethodGet, tgt.String(), nil)
		if err != nil {
			return nil, false
		}
		for k, v := range hdr {
			up.Header.Set(k, v)
		}
		got, err := proxyClient.Do(up)
		if err != nil {
			continue
		}
		if got.StatusCode < 400 {
			b, _ := io.ReadAll(io.LimitReader(got.Body, 8<<20))
			got.Body.Close()
			return b, true
		}
		got.Body.Close()
		if i == len(attempts)-1 {
			log.Printf("serveSubtitle: upstream HTTP %d for %s (tried %d header sets)", got.StatusCode, tgt.String(), len(attempts))
		}
	}
	return nil, false
}

var (
	srtHeader   = regexp.MustCompile(`^\x{feff}?\s*\d+\s*\r?\n\d\d:\d\d:\d\d,\d\d\d\s*-->`)
	srtTimeline = regexp.MustCompile(`(\d\d:\d\d:\d\d),(\d\d\d)`)
)

func srtToVTT(srt []byte) []byte {
	s := strings.TrimPrefix(string(srt), "\ufeff")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = srtTimeline.ReplaceAllString(s, "$1.$2")
	return []byte("WEBVTT\n\n" + strings.TrimLeft(s, "\n"))
}
