package mangabaka

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/anilistrl"
	"tsunagu/backend/internal/metadata"
	"tsunagu/backend/internal/titlematch"
)

// Key is the name MangaBaka matches are stored under.
const Key = "mangabaka"

const apiURL = "https://api.mangabaka.org/v2/series"

// api looks series up on MangaBaka, which allows 30 requests a minute: enough for single titles, not bulk.
type api struct {
	http  *http.Client
	limit *anilistrl.Limiter
}

func newAPI() *api {
	return &api{http: &http.Client{Timeout: 15 * time.Second}, limit: anilistrl.NewLimiter(2 * time.Second)}
}

// pageURL is a series' page.
func pageURL(id int64) string { return "https://mangabaka.org/" + strconv.FormatInt(id, 10) }

// coverURL sizes a cover from its URL template.
func coverURL(template string) string {
	if template == "" {
		return ""
	}
	return strings.NewReplacer("{width}", "480", "{format}", "jpg").Replace(template)
}

func statusOf(s string) string {
	switch s {
	case "releasing":
		return "Ongoing"
	case "completed":
		return "Completed"
	case "hiatus":
		return "Hiatus"
	case "cancelled":
		return "Cancelled"
	case "upcoming":
		return "Upcoming"
	}
	return ""
}

// weightOf puts a tag's weight on the 0-100 scale tags use.
func weightOf(w string) int {
	switch w {
	case "defining":
		return 100
	case "core":
		return 75
	case "recurrent":
		return 50
	case "incidental":
		return 25
	}
	return 0
}

// adult reports whether a content rating is erotica or pornography.
func adult(rating string) bool { return rating == "erotica" || rating == "pornographic" }

// series is a series as the API and the database dump both describe it.
type series struct {
	ID            int64         `json:"id"`
	Type          string        `json:"type"`
	Status        string        `json:"status"`
	ContentRating string        `json:"content_rating"`
	MergedWith    *int64        `json:"merged_with"`
	Titles        []seriesTitle `json:"titles"`
	Cover         struct {
		URLTemplate string `json:"url_template"`
	} `json:"cover"`
	Authors   []string `json:"authors"`
	Published struct {
		StartDate string `json:"start_date"`
	} `json:"published"`
	Tags   []seriesTag `json:"tags"`
	Source struct {
		AniList struct {
			ID int64 `json:"id"`
		} `json:"anilist"`
	} `json:"source"`
}

type seriesTitle struct {
	Language  string   `json:"language"`
	Traits    []string `json:"traits"`
	Title     string   `json:"title"`
	IsPrimary bool     `json:"is_primary"`
}

type seriesTag struct {
	Name      string `json:"name"`
	IsGenre   bool   `json:"is_genre"`
	IsSpoiler bool   `json:"is_spoiler"`
	Weight    string `json:"weight"`
}

func (b *api) get(ctx context.Context, u string, out any) error {
	if err := b.limit.Wait(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := b.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("mangabaka: %w: too many requests, try again in a minute", metadata.ErrRateLimited)
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("mangabaka: %s: %s", resp.Status, raw[:min(len(raw), 200)])
	}
	return json.Unmarshal(raw, out)
}

func (b *api) Search(ctx context.Context, query string, ct metadata.ContentType) ([]metadata.Candidate, error) {
	if ct == metadata.Anime {
		return nil, nil
	}
	v := url.Values{"q": {query}, "limit": {"10"}}
	if ct == metadata.Novel {
		v.Add("type", "novel")
	} else {
		v.Add("type_not", "novel")
	}
	var res struct {
		Data []series `json:"data"`
	}
	if err := b.get(ctx, apiURL+"/search?"+v.Encode(), &res); err != nil {
		return nil, err
	}
	out := make([]metadata.Candidate, 0, len(res.Data))
	for _, s := range res.Data {
		out = append(out, s.candidate())
	}
	return out, nil
}

// Fetch gives a series with its tags, following a merge to the series it became.
func (b *api) Fetch(ctx context.Context, providerID string) (*metadata.Candidate, error) {
	id := providerID
	for range 3 {
		var res struct {
			Data series `json:"data"`
		}
		if err := b.get(ctx, apiURL+"/"+url.PathEscape(id)+"?schema=full", &res); err != nil {
			return nil, err
		}
		if res.Data.MergedWith == nil {
			c := res.Data.candidate()
			return &c, nil
		}
		id = strconv.FormatInt(*res.Data.MergedWith, 10)
	}
	return nil, fmt.Errorf("mangabaka: series %s merges in a loop", providerID)
}

// candidate maps a series to a match: its English primary name is its title.
func (s series) candidate() metadata.Candidate {
	c := metadata.Candidate{
		Provider:   Key,
		ProviderID: strconv.FormatInt(s.ID, 10),
		URL:        pageURL(s.ID),
		CoverURL:   coverURL(s.Cover.URLTemplate),
		Status:     statusOf(s.Status),
		Authors:    s.Authors,
		IsAdult:    adult(s.ContentRating),
	}
	if s.Source.AniList.ID != 0 {
		c.AniListID = strconv.FormatInt(s.Source.AniList.ID, 10)
	}
	if len(s.Published.StartDate) >= 4 {
		c.StartYear, _ = strconv.Atoi(s.Published.StartDate[:4])
	}
	for _, t := range s.Titles {
		kind := "synonym"
		switch {
		case slices.Contains(t.Traits, "native"):
			kind = "native"
		case t.Language == "en" && t.IsPrimary:
			kind = "english"
		}
		c.Names = append(c.Names, titlematch.Name{Text: t.Title, Kind: kind})
		if kind == "english" && c.PrimaryTitle == "" {
			c.PrimaryTitle = t.Title
		}
	}
	if c.PrimaryTitle == "" && len(c.Names) > 0 {
		c.PrimaryTitle = c.Names[0].Text
	}
	for _, t := range s.Tags {
		if t.IsGenre {
			c.Genres = append(c.Genres, t.Name)
			continue
		}
		c.Tags = append(c.Tags, metadata.Tag{Name: t.Name, Weight: weightOf(t.Weight), Spoiler: t.IsSpoiler})
	}
	return c
}
