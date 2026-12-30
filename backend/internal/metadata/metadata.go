package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"strconv"

	"tsunagu/backend/internal/contenttype"
	"tsunagu/backend/internal/titlematch"
)

// AniList is the source other sources tie their entries to.
const AniList = "anilist"

// ErrRateLimited means a source asked to slow down; background work stops until later.
var ErrRateLimited = errors.New("rate limited")

// Provider looks up single titles on a source.
type Provider interface {
	Search(ctx context.Context, query string, ct ContentType) ([]Candidate, error)
	Fetch(ctx context.Context, providerID string) (*Candidate, error)
}

// Tag is one of a provider's tags, with how strongly it applies (0-100) and whether naming it spoils the story.
type Tag struct {
	Name    string
	Weight  int
	Spoiler bool
}

type ContentType string

const (
	Manga ContentType = contenttype.Manga
	Novel ContentType = contenttype.Novel
	Anime ContentType = contenttype.Anime
)

type Candidate struct {
	Provider     string
	ProviderID   string
	URL          string
	PrimaryTitle string
	// Names are every name the entry lists: English, romaji, native and synonyms.
	Names       []titlematch.Name
	Description string
	CoverURL    string
	Status      string
	Authors     []string
	Artists     []string
	Genres      []string
	Tags        []Tag
	StartYear   int
	IsAdult     bool
	// AniListID is the AniList entry another provider ties this one to.
	AniListID string
}

// Digest changes whenever anything stored from the entry would.
func (c Candidate) Digest() string {
	b, _ := json.Marshal(c)
	h := fnv.New64a()
	h.Write(b)
	return strconv.FormatUint(h.Sum64(), 36)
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
