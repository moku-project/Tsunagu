package metadata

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
	"tsunagu/backend/internal/titlematch"
)

// MangaBakaProvider is the name MangaBaka matches are stored under, by the API and the dump import alike.
const MangaBakaProvider = "mangabaka"

const mangaBakaAPI = "https://api.mangabaka.org/v2/series"

// MangaBaka looks series up on its API, which allows 30 requests a minute: enough for single titles, not bulk.
type MangaBaka struct {
	http  *http.Client
	limit *anilistrl.Limiter
}

func NewMangaBaka() *MangaBaka {
	return &MangaBaka{http: &http.Client{Timeout: 15 * time.Second}, limit: anilistrl.NewLimiter(2 * time.Second)}
}

func (b *MangaBaka) Key() string { return MangaBakaProvider }

// mangaBakaURL is a series' page.
func mangaBakaURL(id int64) string { return "https://mangabaka.org/" + strconv.FormatInt(id, 10) }

// mangaBakaCover sizes a cover from its URL template.
func mangaBakaCover(template string) string {
	if template == "" {
		return ""
	}
	return strings.NewReplacer("{width}", "480", "{format}", "jpg").Replace(template)
}

func mangaBakaStatus(s string) string {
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

// mangaBakaWeight puts a tag's weight on the 0-100 scale tags use.
func mangaBakaWeight(w string) int {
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

// mangaBakaAdult reports whether a content rating is erotica or pornography.
func mangaBakaAdult(rating string) bool { return rating == "erotica" || rating == "pornographic" }

// MangaBakaSeries is a series as the API and the database dump both describe it.
type MangaBakaSeries struct {
	ID            int64            `json:"id"`
	Type          string           `json:"type"`
	Status        string           `json:"status"`
	ContentRating string           `json:"content_rating"`
	MergedWith    *int64           `json:"merged_with"`
	Titles        []MangaBakaTitle `json:"titles"`
	Cover         struct {
		URLTemplate string `json:"url_template"`
	} `json:"cover"`
	Authors   []string `json:"authors"`
	Published struct {
		StartDate string `json:"start_date"`
	} `json:"published"`
	Tags   []MangaBakaTag `json:"tags"`
	Source struct {
		AniList struct {
			ID int64 `json:"id"`
		} `json:"anilist"`
	} `json:"source"`
}

type MangaBakaTitle struct {
	Language  string   `json:"language"`
	Traits    []string `json:"traits"`
	Title     string   `json:"title"`
	IsPrimary bool     `json:"is_primary"`
}

type MangaBakaTag struct {
	Name      string `json:"name"`
	IsGenre   bool   `json:"is_genre"`
	IsSpoiler bool   `json:"is_spoiler"`
	Weight    string `json:"weight"`
}

func (b *MangaBaka) get(ctx context.Context, u string, out any) error {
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
		return fmt.Errorf("mangabaka: too many searches, try again in a minute")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("mangabaka: %s: %s", resp.Status, snip(string(raw), 200))
	}
	return json.Unmarshal(raw, out)
}

func (b *MangaBaka) Search(ctx context.Context, query string, ct ContentType) ([]Candidate, error) {
	if ct == Anime {
		return nil, nil
	}
	v := url.Values{"q": {query}, "limit": {"10"}}
	if ct == Novel {
		v.Add("type", "novel")
	} else {
		v.Add("type_not", "novel")
	}
	var res struct {
		Data []MangaBakaSeries `json:"data"`
	}
	if err := b.get(ctx, mangaBakaAPI+"/search?"+v.Encode(), &res); err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(res.Data))
	for _, s := range res.Data {
		out = append(out, s.Candidate())
	}
	return out, nil
}

// Fetch gives a series with its tags, following a merge to the series it became.
func (b *MangaBaka) Fetch(ctx context.Context, providerID string) (*Candidate, error) {
	id := providerID
	for range 3 {
		var res struct {
			Data MangaBakaSeries `json:"data"`
		}
		if err := b.get(ctx, mangaBakaAPI+"/"+url.PathEscape(id)+"?schema=full", &res); err != nil {
			return nil, err
		}
		if res.Data.MergedWith == nil {
			c := res.Data.Candidate()
			return &c, nil
		}
		id = strconv.FormatInt(*res.Data.MergedWith, 10)
	}
	return nil, fmt.Errorf("mangabaka: series %s merges in a loop", providerID)
}

// Candidate maps a series to a match: its English primary name is its title.
func (s MangaBakaSeries) Candidate() Candidate {
	c := Candidate{
		Provider:   MangaBakaProvider,
		ProviderID: strconv.FormatInt(s.ID, 10),
		URL:        mangaBakaURL(s.ID),
		CoverURL:   mangaBakaCover(s.Cover.URLTemplate),
		Status:     mangaBakaStatus(s.Status),
		Authors:    s.Authors,
		IsAdult:    mangaBakaAdult(s.ContentRating),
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
		c.Tags = append(c.Tags, Tag{Name: t.Name, Weight: mangaBakaWeight(t.Weight), Spoiler: t.IsSpoiler})
	}
	return c
}
