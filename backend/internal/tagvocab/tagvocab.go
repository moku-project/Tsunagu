// Package tagvocab maps the genre and tag names sources and providers use onto one vocabulary.
package tagvocab

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

type Kind string

const (
	Genre       Kind = "genre"
	Theme       Kind = "theme"
	Demographic Kind = "demographic"
	Format      Kind = "format"
	Content     Kind = "content"
	// Unknown is a name outside the vocabulary, kept as the source wrote it.
	Unknown Kind = ""
)

type Tag struct {
	Name string
	Kind Kind
}

type entry struct {
	name    string
	kind    Kind
	aliases []string
}

var vocab = []entry{
	{"Action", Genre, nil},
	{"Adventure", Genre, nil},
	{"Comedy", Genre, nil},
	{"Drama", Genre, nil},
	{"Ecchi", Genre, nil},
	{"Fantasy", Genre, nil},
	{"Hentai", Genre, nil},
	{"Horror", Genre, nil},
	{"Mahou Shoujo", Genre, []string{"Mahou Shojo", "Maho Shojo", "Magical Girl", "Magical Girls"}},
	{"Mecha", Genre, []string{"Mechs", "Robots"}},
	{"Music", Genre, []string{"Musical"}},
	{"Mystery", Genre, nil},
	{"Psychological", Genre, nil},
	{"Romance", Genre, nil},
	{"Sci-Fi", Genre, []string{"Science Fiction", "SciFi", "SF", "Science-Fiction"}},
	{"Slice of Life", Genre, []string{"SoL"}},
	{"Sports", Genre, []string{"Sport"}},
	{"Supernatural", Genre, nil},
	{"Thriller", Genre, []string{"Suspense"}},
	{"Tragedy", Genre, nil},
	{"Historical", Genre, []string{"History"}},
	{"Crime", Genre, nil},
	{"Philosophical", Genre, []string{"Philosophy"}},
	{"Parody", Genre, nil},
	{"Boys' Love", Genre, []string{"BL", "Yaoi", "Shounen Ai", "Shonen Ai"}},
	{"Girls' Love", Genre, []string{"GL", "Yuri", "Shoujo Ai", "Shojo Ai"}},
	{"Wuxia", Genre, nil},
	{"Xianxia", Genre, nil},
	{"Xuanhuan", Genre, nil},

	{"Shounen", Demographic, []string{"Shonen"}},
	{"Shoujo", Demographic, []string{"Shojo"}},
	{"Seinen", Demographic, nil},
	{"Josei", Demographic, nil},
	{"Kodomo", Demographic, []string{"Kids", "Children", "Kodomomuke"}},

	{"Manga", Format, []string{"Japanese"}},
	{"Manhwa", Format, []string{"Korean"}},
	{"Manhua", Format, []string{"Chinese"}},
	{"Webtoon", Format, []string{"Webtoons", "Long Strip", "Web Comic", "Webcomic"}},
	{"Oneshot", Format, []string{"One Shot"}},
	{"Doujinshi", Format, []string{"Doujin"}},
	{"Anthology", Format, nil},
	{"4-Koma", Format, []string{"Yonkoma"}},
	{"Adaptation", Format, nil},
	{"Full Color", Format, []string{"Full Colour", "Colored", "Coloured"}},
	{"Award Winning", Format, nil},
	{"CGI", Format, nil},
	{"Light Novel", Format, []string{"LN"}},
	{"Web Novel", Format, []string{"WN"}},

	{"Mature", Content, nil},
	{"Smut", Content, nil},
	{"Adult", Content, nil},
	{"Gore", Content, nil},
	{"Sexual Violence", Content, nil},
	{"Nudity", Content, nil},
	{"Suggestive", Content, nil},

	{"Isekai", Theme, []string{"Another World", "Transported to Another World"}},
	{"Reincarnation", Theme, []string{"Reincarnated"}},
	{"Regression", Theme, []string{"Regressor", "Second Chance"}},
	{"Time Travel", Theme, nil},
	{"Harem", Theme, nil},
	{"Reverse Harem", Theme, nil},
	{"Martial Arts", Theme, nil},
	{"Cultivation", Theme, nil},
	{"School Life", Theme, []string{"School"}},
	{"Military", Theme, nil},
	{"Survival", Theme, nil},
	{"Post-Apocalyptic", Theme, []string{"Apocalypse", "Apocalyptic"}},
	{"Vampires", Theme, []string{"Vampire"}},
	{"Zombies", Theme, []string{"Zombie"}},
	{"Monsters", Theme, []string{"Monster"}},
	{"Monster Girls", Theme, []string{"Monster Girl"}},
	{"Demons", Theme, []string{"Demon"}},
	{"Magic", Theme, nil},
	{"Super Power", Theme, []string{"Superpower", "Superpowers", "Super Powers"}},
	{"Superhero", Theme, []string{"Superheroes", "Super Hero", "Super Heroes"}},
	{"Video Games", Theme, []string{"Video Game", "Game", "Games", "Gaming"}},
	{"Virtual Reality", Theme, []string{"VR", "VRMMO"}},
	{"Cooking", Theme, []string{"Food", "Gourmet"}},
	{"Medical", Theme, []string{"Medicine"}},
	{"Delinquents", Theme, []string{"Delinquent"}},
	{"Office Workers", Theme, []string{"Office", "Office Worker", "Workplace"}},
	{"Idols", Theme, []string{"Idol"}},
	{"Mythology", Theme, nil},
	{"Ninja", Theme, nil},
	{"Samurai", Theme, nil},
	{"Space", Theme, nil},
	{"Aliens", Theme, []string{"Alien"}},
	{"Animals", Theme, []string{"Animal"}},
	{"Villainess", Theme, nil},
	{"Gender Bender", Theme, []string{"Genderswap", "Gender Swap", "Gender Bending"}},
	{"Crossdressing", Theme, []string{"Cross Dressing", "Crossdresser"}},
	{"Revenge", Theme, nil},
	{"Police", Theme, nil},
	{"Detective", Theme, nil},
	{"Mafia", Theme, []string{"Yakuza"}},
	{"Family Life", Theme, []string{"Family"}},
	{"Coming of Age", Theme, nil},
	{"Love Triangle", Theme, nil},
	{"Childhood Friends", Theme, nil},
	{"Age Gap", Theme, nil},
	{"Workplace Romance", Theme, nil},
	{"Royalty", Theme, []string{"Royal", "Nobility"}},
	{"Tower Climbing", Theme, nil},
	{"Dungeon", Theme, []string{"Dungeons"}},
	{"Necromancy", Theme, []string{"Necromancer"}},
	{"Overpowered Protagonist", Theme, []string{"OP MC", "Overpowered MC", "OP Protagonist"}},
	{"Anti-Hero", Theme, []string{"Antihero"}},
}

var index = func() map[string]Tag {
	m := make(map[string]Tag, len(vocab)*2)
	for _, e := range vocab {
		t := Tag{Name: e.name, Kind: e.kind}
		m[key(e.name)] = t
		for _, a := range e.aliases {
			m[key(a)] = t
		}
	}
	return m
}()

// key folds case, accents, punctuation and spacing, so "Sci-fi" and "sci fi" compare equal.
func key(s string) string {
	var b strings.Builder
	space := true
	for _, r := range norm.NFKD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r), r == '\'', r == '’':
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			b.WriteRune(unicode.ToLower(r))
			space = false
		default:
			if !space {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimSpace(norm.NFC.String(b.String()))
}

// Sources that sort their tags write them as "Format:long_strip" or "Theme: School Life".
var categoryPrefixes = map[string]bool{
	"format": true, "theme": true, "themes": true, "genre": true, "genres": true,
	"demographic": true, "content": true, "content rating": true, "content warning": true,
}

var parenthetical = regexp.MustCompile(`\s*\([^()]*\)\s*$`)

// strip drops a category prefix and surrounding marks like a leading "#".
func strip(raw string) string {
	if i := strings.IndexByte(raw, ':'); i > 0 && categoryPrefixes[key(raw[:i])] {
		raw = raw[i+1:]
	}
	raw = strings.ReplaceAll(raw, "_", " ")
	return splitCamel(strings.TrimFunc(raw, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != ')' && r != '+' && r != '!'
	}))
}

// splitCamel spaces a one-word name like "MaleProtagonist"; one starting lowercase, like "iPhone", is a word.
func splitCamel(name string) string {
	r := []rune(name)
	if len(r) == 0 || !unicode.IsUpper(r[0]) || strings.ContainsRune(name, ' ') {
		return name
	}
	var b strings.Builder
	for i, c := range r {
		if i > 0 && unicode.IsUpper(c) && unicode.IsLower(r[i-1]) {
			b.WriteByte(' ')
		}
		b.WriteRune(c)
	}
	return b.String()
}

func lookup(name string) (Tag, bool) {
	if t, ok := index[key(name)]; ok {
		return t, true
	}
	// "Seinen(M)" is still Seinen.
	if bare := parenthetical.ReplaceAllString(name, ""); bare != name {
		t, ok := index[key(bare)]
		return t, ok
	}
	return Tag{}, false
}

// Canonical gives the vocabulary's tag for a name, else the name tidied; false for a name with no letters.
func Canonical(raw string) (Tag, bool) {
	name := strip(raw)
	// A lone Latin letter, like "S", is a source's stray mark, not a tag.
	if k := key(name); k == "" || (len(k) == 1 && k[0] < unicode.MaxASCII) {
		return Tag{}, false
	}
	if t, ok := lookup(name); ok {
		return t, true
	}
	return Tag{Name: tidy(name)}, true
}

// Expand splits a name like "Action & Adventure" when every part is in the vocabulary.
func Expand(raw string) []Tag {
	name := strip(raw)
	if _, ok := lookup(name); !ok {
		if parts := strings.FieldsFunc(name, func(r rune) bool { return r == '&' || r == '/' }); len(parts) > 1 {
			tags := make([]Tag, 0, len(parts))
			for _, p := range parts {
				t, ok := lookup(strings.TrimSpace(p))
				if !ok {
					tags = nil
					break
				}
				tags = append(tags, t)
			}
			if tags != nil {
				return tags
			}
		}
	}
	if t, ok := Canonical(raw); ok {
		return []Tag{t}
	}
	return nil
}

// tidy collapses spacing and title-cases a name written all in one case.
func tidy(name string) string {
	s := strings.Join(strings.Fields(name), " ")
	if s != strings.ToLower(s) && s != strings.ToUpper(s) {
		return s
	}
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}
