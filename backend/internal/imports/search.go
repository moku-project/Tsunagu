package imports

import (
	"context"
	"log"
	"strings"
	"time"
	"unicode"

	"tsunagu/backend/internal/db/sqlcgen"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
	"tsunagu/backend/internal/titlematch"
)

const (
	// A wrong match is worse than none: unmatched titles keep their tracking and get a source later.
	acceptScore = 0.7
	sureScore   = 0.85
	// Each name searched is a request to the source.
	searchedNames = 3
	searchGap     = 400 * time.Millisecond
)

type hit struct {
	ext   sqlcgen.Extension
	entry *sandboxv1.EntrySummary
	score float64
}

// find searches the chosen sources for the entry, taking the first sure match or the best good one.
func (r *runner) find(ctx context.Context, e Entry) (*hit, error) {
	var best *hit
	for _, ext := range r.sources {
		if ext.ContentType != e.ContentType {
			continue
		}
		c, err := r.client(ctx)
		if err != nil {
			return nil, err
		}
		for _, q := range searchQueries(e, ext.Lang) {
			if err := r.pause(ctx); err != nil {
				return nil, err
			}
			resp, err := c.Search(ctx, ext.PackageName, q, 1, nil)
			if err != nil {
				log.Printf("import: search %s for %q: %v", ext.Name, q, err)
				break
			}
			for _, res := range resp.GetResults() {
				s := titlematch.Best(e.AllNames(), []string{res.GetTitle()})
				if best == nil || s > best.score {
					best = &hit{ext: ext, entry: res, score: s}
				}
			}
			if best != nil && best.score >= sureScore {
				return best, nil
			}
		}
	}
	if best != nil && best.score >= acceptScore {
		return best, nil
	}
	return nil, nil
}

func (r *runner) pause(ctx context.Context) error {
	if wait := time.Until(r.lastSearch.Add(searchGap)); wait > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	r.lastSearch = time.Now()
	return nil
}

// Sources in these languages use the original script, so the native name is searched first.
var nativeFirst = map[string]bool{"ja": true, "zh": true, "zh-hans": true, "zh-hant": true, "ko": true}

func searchQueries(e Entry, lang string) []string {
	names := e.AllNames()
	if nativeFirst[strings.ToLower(lang)] {
		var native, rest []string
		for _, n := range names {
			if isCJK(n) {
				native = append(native, n)
			} else {
				rest = append(rest, n)
			}
		}
		names = append(native, rest...)
	}
	if len(names) > searchedNames {
		names = names[:searchedNames]
	}
	return names
}

func isCJK(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return true
		}
	}
	return false
}
