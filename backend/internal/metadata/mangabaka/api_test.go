package mangabaka

import (
	"encoding/json"
	"testing"
)

func TestSeriesBecomeCandidates(t *testing.T) {
	var s series
	if err := json.Unmarshal([]byte(`{
		"id": 2060, "type": "manhwa", "status": "releasing", "content_rating": "suggestive",
		"titles": [
			{"language": "ko", "traits": ["native"], "title": "전지적 독자 시점", "is_primary": true},
			{"language": "en", "traits": ["official"], "title": "Omniscient Reader's Viewpoint", "is_primary": true},
			{"language": "en", "traits": [], "title": "ORV", "is_primary": false}
		],
		"cover": {"url_template": "https://cdn.example/w{width}/abc.{format}"},
		"authors": ["Singsyong"],
		"published": {"start_date": "2020-05-26"},
		"source": {"anilist": {"id": 119257}},
		"tags": [
			{"name": "Action", "is_genre": true, "is_spoiler": false, "weight": "defining"},
			{"name": "Apocalypse", "is_genre": false, "is_spoiler": false, "weight": "core"},
			{"name": "Twist", "is_genre": false, "is_spoiler": true, "weight": "incidental"}
		]
	}`), &s); err != nil {
		t.Fatal(err)
	}
	c := s.candidate()
	if c.Provider != Key || c.ProviderID != "2060" || c.URL != "https://mangabaka.org/2060" || c.PrimaryTitle != "Omniscient Reader's Viewpoint" {
		t.Errorf("id %q url %q title %q", c.ProviderID, c.URL, c.PrimaryTitle)
	}
	if c.CoverURL != "https://cdn.example/w480/abc.jpg" || c.Status != "Ongoing" || c.StartYear != 2020 || c.IsAdult || c.AniListID != "119257" {
		t.Errorf("cover %q status %q year %d adult %v anilist %q", c.CoverURL, c.Status, c.StartYear, c.IsAdult, c.AniListID)
	}
	if len(c.Genres) != 1 || c.Genres[0] != "Action" || len(c.Tags) != 2 || c.Tags[0].Weight != 75 || !c.Tags[1].Spoiler {
		t.Errorf("genres %v tags %+v", c.Genres, c.Tags)
	}
	if len(c.Names) != 3 || c.Names[0].Kind != "native" || c.Names[2].Kind != "synonym" {
		t.Errorf("names %+v", c.Names)
	}
}
