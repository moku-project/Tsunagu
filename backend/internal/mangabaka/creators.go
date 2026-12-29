package mangabaka

import (
	"regexp"
	"sort"
	"strings"

	"tsunagu/backend/internal/titlematch"
)

var (
	creatorRoles = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
	creatorSplit = regexp.MustCompile(`(?i)[,;/&|\n]|\sand\s|\sx\s`)
	// Placeholders and role words name nobody.
	creatorFiller = map[string]bool{
		"the": true, "and": true, "art": true, "story": true, "original": true, "studio": true, "studios": true,
		"unknown": true, "various": true, "anonymous": true, "author": true, "artist": true, "comics": true, "webtoon": true,
	}
)

// creators is how a work's creators are compared. Names are written many ways across sites, so a mismatch
// proves nothing; only agreement counts.
type creators struct {
	// names are each name with its parts sorted, and with its spaces dropped.
	names map[string]bool
	words map[string]bool
}

func creatorsOf(lists ...string) creators {
	c := creators{names: map[string]bool{}, words: map[string]bool{}}
	for _, l := range lists {
		for _, name := range creatorSplit.Split(creatorRoles.ReplaceAllString(l, " "), -1) {
			var parts []string
			for _, w := range strings.Fields(titlematch.Normalize(name)) {
				if !creatorFiller[w] {
					parts = append(parts, w)
				}
			}
			if len(parts) == 0 {
				continue
			}
			c.names[strings.Join(parts, "")] = true
			sorted := append([]string(nil), parts...)
			sort.Strings(sorted)
			c.names[strings.Join(sorted, " ")] = true
			for _, w := range parts {
				if len([]rune(w)) >= 3 {
					c.words[w] = true
				}
			}
		}
	}
	return c
}

// agree reports whether both sides name the same person: one whole name, or two parts of names.
func (c creators) agree(o creators) bool {
	for n := range c.names {
		if o.names[n] {
			return true
		}
	}
	shared := 0
	for w := range c.words {
		if o.words[w] {
			shared++
		}
	}
	return shared >= 2
}
