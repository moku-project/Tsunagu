package tagvocab

import (
	"reflect"
	"testing"
)

func TestCanonical(t *testing.T) {
	cases := []struct {
		raw  string
		want Tag
	}{
		{"Sci-fi", Tag{"Sci-Fi", Genre}},
		{"science   fiction", Tag{"Sci-Fi", Genre}},
		{"Shonen", Tag{"Shounen", Demographic}},
		{"Shounen-Ai", Tag{"Boys' Love", Genre}},
		{"Boys Love", Tag{"Boys' Love", Genre}},
		{"Slice-of-Life", Tag{"Slice of Life", Genre}},
		{"long strip", Tag{"Webtoon", Format}},
		{"Mahō Shōjo", Tag{"Mahou Shoujo", Genre}},
		{"4 koma", Tag{"4-Koma", Format}},
		{"tower defense", Tag{"Tower Defense", Unknown}},
		{"SYSTEM", Tag{"System", Unknown}},
		{"  Cute  Girls ", Tag{"Cute Girls", Unknown}},
		{"iPhone Apps", Tag{"iPhone Apps", Unknown}},
		{"MaleProtagonist", Tag{"Male Protagonist", Unknown}},
		{"SliceOfLife", Tag{"Slice of Life", Genre}},
		{"iPhone", Tag{"iPhone", Unknown}},
		{"#Male Protagonist", Tag{"Male Protagonist", Unknown}},
		{"Format:long_strip", Tag{"Webtoon", Format}},
		{"Theme:school_life", Tag{"School Life", Theme}},
		{"Content rating: Suggestive", Tag{"Suggestive", Content}},
		{"Seinen(M)", Tag{"Seinen", Demographic}},
		{"LGBTQ+ Themes", Tag{"LGBTQ+ Themes", Unknown}},
		{"Ratio: 16:9", Tag{"Ratio: 16:9", Unknown}},
	}
	for _, c := range cases {
		got, ok := Canonical(c.raw)
		if !ok || got != c.want {
			t.Errorf("Canonical(%q) = %+v, %v; want %+v", c.raw, got, ok, c.want)
		}
	}
	if _, ok := Canonical(" - "); ok {
		t.Error("a name with no letters should be dropped")
	}
}

func TestExpand(t *testing.T) {
	cases := map[string][]Tag{
		"Action & Adventure": {{"Action", Genre}, {"Adventure", Genre}},
		"Sci-Fi & Fantasy":   {{"Sci-Fi", Genre}, {"Fantasy", Genre}},
		"Magical Creature/s": {{"Magical Creature/s", Unknown}},
		"Tom & Jerry":        {{"Tom & Jerry", Unknown}},
		"":                   nil,
	}
	for raw, want := range cases {
		if got := Expand(raw); !reflect.DeepEqual(got, want) {
			t.Errorf("Expand(%q) = %+v, want %+v", raw, got, want)
		}
	}
}

func TestVocabHasNoCollisions(t *testing.T) {
	owner := map[string]string{}
	for _, e := range vocab {
		for _, n := range append([]string{e.name}, e.aliases...) {
			k := key(n)
			if prev, ok := owner[k]; ok && prev != e.name {
				t.Errorf("%q maps to both %q and %q", n, prev, e.name)
			}
			owner[k] = e.name
		}
	}
}
