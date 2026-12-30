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

const AniList = "anilist"

// ErrRateLimited means a source asked to slow down; background work pauses.
var ErrRateLimited = errors.New("rate limited")

type Provider interface {
	Search(ctx context.Context, query string, ct ContentType) ([]Candidate, error)
	Fetch(ctx context.Context, providerID string) (*Candidate, error)
}

// Tag weight is 0-100; Spoiler marks tags that give the story away.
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
	Names        []titlematch.Name
	Description  string
	CoverURL     string
	Status       string
	Authors      []string
	Artists      []string
	Genres       []string
	Tags         []Tag
	StartYear    int
	IsAdult      bool
	AniListID    string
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

// AutoApplyScore is the name similarity needed to match without asking.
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
