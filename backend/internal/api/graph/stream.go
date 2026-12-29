package graph

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"tsunagu/backend/internal/api/graph/model"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
)

func proxyResourceURL(route, mediaID, chapterID, absURL string, headers map[string]string) string {
	q := url.Values{}
	q.Set("u", base64.RawURLEncoding.EncodeToString([]byte(absURL)))
	if len(headers) > 0 {
		if j, err := json.Marshal(headers); err == nil {
			q.Set("h", base64.RawURLEncoding.EncodeToString(j))
		}
	}
	return fmt.Sprintf("/content/%s/%s/%s?%s", mediaID, chapterID, route, q.Encode())
}

func parseSourceLabel(label string) (kind, server string) {
	l := strings.ToLower(label)
	switch {
	case strings.Contains(l, "hard sub"), strings.Contains(l, "hardsub"):
		kind = "hardsub"
	case strings.Contains(l, "soft sub"), strings.Contains(l, "softsub"):
		kind = "softsub"
	case dubWord.MatchString(l):
		kind = "dub"
	case subWord.MatchString(l):
		kind = "sub"
	}
	if i := strings.Index(label, " - "); i > 0 && i <= 24 {
		server = strings.TrimSpace(label[:i])
	}
	return kind, server
}

var (
	dubWord = regexp.MustCompile(`\bdub\b`)
	subWord = regexp.MustCompile(`\bsub\b`)
)

func toVideoStream(info *sandboxv1.StreamInfo, mediaID, chapterID string) *model.VideoStream {
	videoBase := fmt.Sprintf("/content/%s/%s/video", mediaID, chapterID)
	headers := info.GetHeaders()

	vs := &model.VideoStream{
		URL:         videoBase,
		Sources:     []*model.VideoSource{},
		Subtitles:   []*model.SubtitleTrack{},
		AudioTracks: []*model.AudioTrack{},
		SkipMarkers: []*model.SkipMarker{},
	}

	for _, s := range info.GetSources() {
		kind, server := parseSourceLabel(s.GetLabel())
		src := &model.VideoSource{
			Label:     s.GetLabel(),
			Preferred: s.GetPreferred(),
			Kind:      kind,
			Server:    server,
			URL:       videoBase + "?quality=" + url.QueryEscape(s.GetLabel()),
		}
		if res := s.GetResolution(); res > 0 {
			r := res
			src.Resolution = &r
		}
		vs.Sources = append(vs.Sources, src)
	}

	var subs []*sandboxv1.SubtitleTrack
	// Subtitle hosts often check the same Referer as the video they belong to.
	subHeaders := map[string]map[string]string{}
	addSub := func(t *sandboxv1.SubtitleTrack, h map[string]string) {
		if t.GetUrl() == "" {
			return
		}
		if _, dup := subHeaders[t.GetUrl()]; dup {
			return
		}
		subHeaders[t.GetUrl()] = h
		subs = append(subs, t)
	}
	for _, t := range info.GetSubtitles() {
		addSub(t, headers)
	}
	for _, s := range info.GetSources() {
		h := s.GetHeaders()
		if len(h) == 0 {
			h = headers
		}
		for _, t := range s.GetSubtitles() {
			addSub(t, h)
		}
	}
	for _, t := range subs {
		vs.Subtitles = append(vs.Subtitles, &model.SubtitleTrack{
			Lang: t.GetLang(),
			URL:  proxyResourceURL("subtitle", mediaID, chapterID, t.GetUrl(), subHeaders[t.GetUrl()]),
		})
	}
	for _, t := range info.GetAudioTracks() {
		vs.AudioTracks = append(vs.AudioTracks, &model.AudioTrack{
			Lang: t.GetLang(),
			URL:  proxyResourceURL("hls", mediaID, chapterID, t.GetUrl(), headers),
		})
	}
	for _, ts := range info.GetTimestamps() {
		vs.SkipMarkers = append(vs.SkipMarkers, &model.SkipMarker{
			Type:    ts.GetType(),
			Name:    ts.GetName(),
			StartMs: int32(ts.GetStartMs()),
			EndMs:   int32(ts.GetEndMs()),
		})
	}
	return vs
}

func contentPageURLs(mediaID, chapterID string, count int) []string {
	out := make([]string, 0, count)
	for i := 1; i <= count; i++ {
		out = append(out, fmt.Sprintf("/content/%s/%s/pages/%d", mediaID, chapterID, i))
	}
	return out
}

// pdfPageURLs builds /pdfpage/ sentinel URLs; the client renders them with PDF.js from the raw file at /pdf.
func pdfPageURLs(mediaID, chapterID string, count int) []string {
	out := make([]string, 0, count)
	for i := 1; i <= count; i++ {
		out = append(out, fmt.Sprintf("/content/%s/%s/pdfpage/%d", mediaID, chapterID, i))
	}
	return out
}

func (r *Resolver) chapterIsPdf(ctx context.Context, chapterID int64) (bool, error) {
	return LoadersFromContext(ctx).PdfByChapter.Load(ctx, chapterID)
}
