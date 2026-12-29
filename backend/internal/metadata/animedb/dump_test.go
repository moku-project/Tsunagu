package animedb

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/klauspost/compress/zstd"
)

const sample = `{"$schema":"x","license":{"name":"ODbL"},"lastUpdate":"2026-12-13"}
{"sources":["https://anilist.co/anime/154587","https://myanimelist.net/anime/52991"],"title":"Sousou no Frieren","status":"FINISHED","animeSeason":{"season":"FALL","year":2023},"picture":"p.jpg","synonyms":["Frieren: Beyond Journey's End"],"studios":["madhouse inc."],"tags":["adventure","fantasy","elves","Fantasy"]}
{"sources":["https://myanimelist.net/anime/1"],"title":"Only on MAL","status":"ONGOING","synonyms":[],"tags":["hentai"]}
`

func unpacked(t *testing.T) *dump {
	t.Helper()
	var buf bytes.Buffer
	enc, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	enc.Write([]byte(sample))
	enc.Close()
	d, err := download{}.Unpack(context.Background(), &buf, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d.(*dump)
}

func TestUnpackReadsEveryAnimeAndItsNames(t *testing.T) {
	d := unpacked(t)
	ctx := context.Background()
	var names []string
	if err := d.Names(ctx, func(_ int64, n string, _ bool) { names = append(names, n) }); err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	if want := []string{"Frieren: Beyond Journey's End", "Only on MAL", "Sousou no Frieren"}; !slices.Equal(names, want) {
		t.Errorf("names %q, want %q", names, want)
	}
	links := map[int64]int64{}
	if err := d.AniList(ctx, func(e, al int64) { links[al] = e }); err != nil {
		t.Fatal(err)
	}
	if links[154587] != 1 || len(links) != 1 {
		t.Errorf("AniList links %v, want only 154587 on the first anime", links)
	}
	if got, err := d.Find(context.Background(), "https://myanimelist.net/anime/52991"); err != nil || got != 1 {
		t.Errorf("found the MAL page on anime %d, want 1", got)
	}
}

func TestACandidateListsItsTagsOnce(t *testing.T) {
	d := unpacked(t)
	cs, err := d.Candidates(context.Background(), []int64{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	f := cs[1]
	if f.ProviderID != "https://anilist.co/anime/154587" || f.AniListID != "154587" || f.StartYear != 2023 || f.Status != "Completed" {
		t.Errorf("Frieren read as %+v", f)
	}
	var tags []string
	for _, tg := range f.Tags {
		tags = append(tags, tg.Name)
	}
	if len(f.Genres) != 0 || !slices.Equal(tags, []string{"Adventure", "Fantasy", "Elves"}) {
		t.Errorf("genres %q, tags %q; want no genres, then Adventure, Fantasy and Elves", f.Genres, tags)
	}
	if m := cs[2]; m.ProviderID != "https://myanimelist.net/anime/1" || !m.IsAdult {
		t.Errorf("MAL-only anime read as %+v", m)
	}
}
