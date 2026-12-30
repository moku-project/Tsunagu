package anilist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/metadata"
	"tsunagu/backend/internal/ratelimit"
	"tsunagu/backend/internal/titlematch"
)

const anilistAPI = "https://graphql.anilist.co"

const (
	maxTags    = 60
	maxAuthors = 4
)

type api struct{ http *http.Client }

// Source is AniList: every kind of title, looked up one at a time, and the entries other sources tie theirs to.
func Source() metadata.Source {
	return metadata.Source{
		Key:      metadata.AniList,
		Label:    "AniList",
		Site:     "https://anilist.co",
		Covers:   []metadata.ContentType{metadata.Manga, metadata.Novel, metadata.Anime},
		Lookup:   &api{http: &http.Client{Timeout: 15 * time.Second}},
		Backfill: true,
		Browsed:  []metadata.ContentType{metadata.Anime},
	}
}

func (a *api) query(ctx context.Context, doc string, vars map[string]any, out any) error {
	for attempt := 0; ; attempt++ {
		if err := ratelimit.AniList.Wait(ctx); err != nil {
			return err
		}
		body, _ := json.Marshal(map[string]any{"query": doc, "variables": vars})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, anilistAPI, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp, err := a.http.Do(req)
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode == http.StatusTooManyRequests {
			n, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
			ratelimit.AniList.Backoff(n)
			if attempt == 0 {
				continue
			}
			return fmt.Errorf("anilist: %w: %s: %s", metadata.ErrRateLimited, resp.Status, raw[:min(len(raw), 200)])
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("anilist: %s: %s", resp.Status, raw[:min(len(raw), 200)])
		}

		var env struct {
			Data   json.RawMessage `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return fmt.Errorf("anilist: decode: %w", err)
		}
		if len(env.Errors) > 0 {
			msg := env.Errors[0].Message
			// AniList sometimes rate-limits with a 200 and a GraphQL error instead of a 429.
			if strings.Contains(strings.ToLower(msg), "too many requests") {
				n, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
				ratelimit.AniList.Backoff(n)
				if attempt == 0 {
					continue
				}
				return fmt.Errorf("anilist: %w: %s", metadata.ErrRateLimited, msg)
			}
			return fmt.Errorf("anilist: %s", msg)
		}
		return json.Unmarshal(env.Data, out)
	}
}

const mediaSelection = `
  id type siteUrl format status genres synonyms isAdult
  title { romaji english native }
  description(asHtml: false)
  coverImage { extraLarge large }
  startDate { year }
  staff(perPage: 10, sort: RELEVANCE) { edges { role node { name { full } } } }
  studios(isMain: true) { nodes { name } }
  tags { name rank isGeneralSpoiler isMediaSpoiler }
`

type alMedia struct {
	ID          int                                      `json:"id"`
	Type        string                                   `json:"type"`
	SiteURL     string                                   `json:"siteUrl"`
	Format      string                                   `json:"format"`
	Status      string                                   `json:"status"`
	Genres      []string                                 `json:"genres"`
	Synonyms    []string                                 `json:"synonyms"`
	IsAdult     bool                                     `json:"isAdult"`
	Title       struct{ Romaji, English, Native string } `json:"title"`
	Description string                                   `json:"description"`
	CoverImage  struct{ ExtraLarge, Large string }       `json:"coverImage"`
	StartDate   struct{ Year int }                       `json:"startDate"`
	Staff       struct {
		Edges []struct {
			Role string `json:"role"`
			Node struct {
				Name struct {
					Full string `json:"full"`
				} `json:"name"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"staff"`
	Studios struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"studios"`
	Tags []struct {
		Name             string `json:"name"`
		Rank             int    `json:"rank"`
		IsGeneralSpoiler bool   `json:"isGeneralSpoiler"`
		IsMediaSpoiler   bool   `json:"isMediaSpoiler"`
	} `json:"tags"`
}

func (a *api) Search(ctx context.Context, query string, ct metadata.ContentType) ([]metadata.Candidate, error) {
	vars := map[string]any{"search": query, "type": "MANGA"}
	switch ct {
	case metadata.Anime:
		vars["type"] = "ANIME"
	case metadata.Novel:
		vars["format"] = "NOVEL"
	}
	doc := `query ($search: String, $type: MediaType, $format: MediaFormat) {
      Page(page: 1, perPage: 10) {
        media(search: $search, type: $type, format: $format, sort: SEARCH_MATCH) {` + mediaSelection + `}
      }
    }`
	var out struct {
		Page struct {
			Media []alMedia `json:"media"`
		} `json:"Page"`
	}
	if err := a.query(ctx, doc, vars, &out); err != nil {
		return nil, err
	}
	cands := make([]metadata.Candidate, 0, len(out.Page.Media))
	for _, m := range out.Page.Media {
		if ct == metadata.Manga && m.Format == "NOVEL" {
			continue
		}
		cands = append(cands, toCandidate(m))
	}
	return cands, nil
}

func (a *api) Fetch(ctx context.Context, providerID string) (*metadata.Candidate, error) {
	id, err := strconv.Atoi(providerID)
	if err != nil {
		return nil, fmt.Errorf("bad anilist id %q", providerID)
	}
	doc := `query ($id: Int) { Media(id: $id) {` + mediaSelection + `} }`
	var out struct {
		Media alMedia `json:"Media"`
	}
	if err := a.query(ctx, doc, map[string]any{"id": id}, &out); err != nil {
		return nil, err
	}
	c := toCandidate(out.Media)
	return &c, nil
}

func (a *api) MalID(ctx context.Context, providerID string) (int, error) {
	id, err := strconv.Atoi(providerID)
	if err != nil {
		return 0, fmt.Errorf("bad anilist id %q", providerID)
	}
	var out struct {
		Media struct {
			IDMal int `json:"idMal"`
		} `json:"Media"`
	}
	if err := a.query(ctx, `query ($id: Int) { Media(id: $id) { idMal } }`, map[string]any{"id": id}, &out); err != nil {
		return 0, err
	}
	return out.Media.IDMal, nil
}

func toCandidate(m alMedia) metadata.Candidate {
	names := make([]titlematch.Name, 0, 3+len(m.Synonyms))
	for _, n := range []titlematch.Name{
		{Text: m.Title.English, Kind: "english"}, {Text: m.Title.Romaji, Kind: "romaji"}, {Text: m.Title.Native, Kind: "native"},
	} {
		if n.Text != "" {
			names = append(names, n)
		}
	}
	for _, s := range m.Synonyms {
		if s != "" {
			names = append(names, titlematch.Name{Text: s, Kind: "synonym"})
		}
	}

	primary := m.Title.English
	if primary == "" {
		primary = m.Title.Romaji
	}
	if primary == "" {
		primary = m.Title.Native
	}

	var authors, artists []string
	add := func(list *[]string, name string) {
		if name != "" && len(*list) < maxAuthors && !slices.Contains(*list, name) {
			*list = append(*list, name)
		}
	}
	if m.Type == "ANIME" {
		// Anime sources name the studio as the author, so the match does too.
		for _, s := range m.Studios.Nodes {
			add(&authors, s.Name)
		}
	} else {
		for _, e := range m.Staff.Edges {
			r := strings.ToLower(e.Role)
			if strings.Contains(r, "story") || strings.Contains(r, "original creator") {
				add(&authors, e.Node.Name.Full)
			}
			if strings.Contains(r, "art") {
				add(&artists, e.Node.Name.Full)
			}
		}
	}

	var tags []metadata.Tag
	for _, t := range m.Tags {
		tags = append(tags, metadata.Tag{Name: t.Name, Weight: t.Rank, Spoiler: t.IsGeneralSpoiler || t.IsMediaSpoiler})
		if len(tags) == maxTags {
			break
		}
	}

	cover := m.CoverImage.ExtraLarge
	if cover == "" {
		cover = m.CoverImage.Large
	}

	return metadata.Candidate{
		Provider:     metadata.AniList,
		ProviderID:   strconv.Itoa(m.ID),
		URL:          m.SiteURL,
		PrimaryTitle: primary,
		Names:        names,
		Description:  cleanDescription(m.Description),
		CoverURL:     cover,
		Status:       mapStatus(m.Status),
		Authors:      authors,
		Artists:      artists,
		Genres:       m.Genres,
		Tags:         tags,
		StartYear:    m.StartDate.Year,
		IsAdult:      m.IsAdult,
	}
}

func mapStatus(s string) string {
	switch s {
	case "RELEASING":
		return "Ongoing"
	case "FINISHED":
		return "Completed"
	case "HIATUS":
		return "Hiatus"
	case "CANCELLED":
		return "Cancelled"
	case "NOT_YET_RELEASED":
		return "Upcoming"
	default:
		return ""
	}
}

func cleanDescription(s string) string {
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	out := strings.TrimSpace(b.String())
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return out
}
