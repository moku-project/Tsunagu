package anilist

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestMapStatus(t *testing.T) {
	if mapStatus("RELEASING") != "Ongoing" || mapStatus("FINISHED") != "Completed" {
		t.Error("status map wrong")
	}
	if mapStatus("WHATEVER") != "" {
		t.Error("unknown status should map to empty")
	}
}

func TestCleanDescription(t *testing.T) {
	in := "A <i>hero</i> rises.<br><br>Then falls.<br>The end."
	want := "A hero rises.\n\nThen falls.\nThe end."
	if got := cleanDescription(in); got != want {
		t.Errorf("cleanDescription = %q, want %q", got, want)
	}
}

func TestCreditsWritersAsAuthorsArtistsSeparatelyAndStudiosForAnime(t *testing.T) {
	parse := func(raw string) alMedia {
		var m alMedia
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	manga := toCandidate(parse(`{"id":1,"type":"MANGA","staff":{"edges":[
		{"role":"Story","node":{"name":{"full":"Writer"}}},
		{"role":"Art","node":{"name":{"full":"Drawer"}}},
		{"role":"Story & Art","node":{"name":{"full":"Both"}}},
		{"role":"Editing","node":{"name":{"full":"Editor"}}}]}}`))
	if !slices.Equal(manga.Authors, []string{"Writer", "Both"}) || !slices.Equal(manga.Artists, []string{"Drawer", "Both"}) {
		t.Errorf("manga credits: authors %v, artists %v", manga.Authors, manga.Artists)
	}
	anime := toCandidate(parse(`{"id":2,"type":"ANIME","studios":{"nodes":[{"name":"Studio"}]},
		"staff":{"edges":[{"role":"Original Creator","node":{"name":{"full":"Mangaka"}}}]}}`))
	if !slices.Equal(anime.Authors, []string{"Studio"}) || anime.Artists != nil {
		t.Errorf("anime credits: authors %v, artists %v", anime.Authors, anime.Artists)
	}
}
