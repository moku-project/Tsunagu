package metadata

import (
	"context"

	"tsunagu/backend/internal/titlematch"
)

type Provider interface {
	Key() string
	Search(ctx context.Context, query string, ct ContentType) ([]Candidate, error)
	Fetch(ctx context.Context, providerID string) (*Candidate, error)
}

type ContentType string

const (
	Manga ContentType = "manga"
	Novel ContentType = "novel"
	Anime ContentType = "anime"
)

type Candidate struct {
	ProviderID   string
	URL          string
	PrimaryTitle string
	// Names are every name the entry lists: English, romaji, native and synonyms.
	Names       []titlematch.Name
	Description string
	CoverURL    string
	Status      string
	Authors     []string
	Genres      []string
	Tags        []string
	TagWeights  []int
	StartYear   int
	IsAdult     bool
}

func (c Candidate) nameTexts() []string {
	out := make([]string, len(c.Names))
	for i, n := range c.Names {
		out[i] = n.Text
	}
	return out
}

// AutoApplyScore is how alike a title's names and an entry's must be to match them without asking.
const AutoApplyScore = 0.87

// bestMatch picks the candidate whose names are closest to any of the title's names. Extension sources
// don't report a year, so names are all there is to go on.
func bestMatch(names []string, cands []Candidate) (Candidate, float64) {
	var best Candidate
	bestScore := 0.0
	for _, c := range cands {
		if s := titlematch.Best(names, c.nameTexts()); s > bestScore {
			bestScore, best = s, c
		}
	}
	return best, bestScore
}
