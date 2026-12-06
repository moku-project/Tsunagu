// Package titlematch compares titles of works: whether two names, possibly in different scripts,
// spellings or romanizations, name the same work. It is pure and has no notion of storage.
package titlematch

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Name is one name a work goes by.
type Name struct {
	Text string
	// Kind says what sort of name it is, where known: english, romaji, native or synonym.
	Kind string
}

// Normalize reduces a title to what matters for comparing it: accents and width folded away, letters
// lowercased, punctuation dropped, roman numerals as digits. Letters of every script are kept, so a
// Japanese or Korean title normalizes to itself rather than to nothing.
func Normalize(s string) string {
	var b strings.Builder
	space := true
	for _, r := range norm.NFKD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
			// accents and other combining marks, split off by NFKD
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
	// Recompose what NFKD split apart that isn't an accent: a Hangul syllable comes back as one letter.
	fields := strings.Fields(norm.NFC.String(b.String()))
	for i, f := range fields {
		if n, ok := roman[f]; ok {
			fields[i] = n
		}
	}
	return strings.Join(fields, " ")
}

// roman numerals that stand for sequel numbers. I, V and X are left alone: as words they are too
// often something else.
var roman = map[string]string{"ii": "2", "iii": "3", "iv": "4", "vi": "6", "vii": "7", "viii": "8", "ix": "9"}

var digits = regexp.MustCompile(`[0-9]+`)

// numbers are the numbers in a normalized title: season, part, volume and sequel numbers, and numbers
// that are part of the name. 1 is left out, since a first season usually has no number at all.
func numbers(normalized string) map[int]bool {
	out := map[int]bool{}
	for _, d := range digits.FindAllString(normalized, -1) {
		if n, err := strconv.Atoi(d); err == nil && n != 1 {
			out[n] = true
		}
	}
	return out
}

func sameNumbers(a, b map[int]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for n := range a {
		if !b[n] {
			return false
		}
	}
	return true
}

// ignored are words left out when comparing names: sequel markers, where the number matters and the
// word doesn't ("Season 2", "Part II"), and words sources add about the format rather than the name.
var ignored = map[string]bool{
	"season": true, "part": true, "cour": true, "vol": true, "volume": true, "arc": true,
	"the": true, "manga": true, "manhwa": true, "manhua": true, "webtoon": true, "comic": true,
	"novel": true, "ln": true, "wn": true,
}

// letters is a normalized title without its ignored words, for comparing the words of the name.
func letters(normalized string) string {
	fields := strings.Fields(normalized)
	out := fields[:0]
	for _, f := range fields {
		if !ignored[f] {
			out = append(out, f)
		}
	}
	return strings.Join(out, " ")
}

// numberMismatch scales the score of two names whose numbers disagree: "X" and "X Season 2" are
// related works, not the same one.
const numberMismatch = 0.6

// Similarity scores how alike two normalized titles are, from 0 to 1: the share of character pairs their
// names have in common, lowered when their numbers disagree.
func Similarity(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	la, lb := letters(a), letters(b)
	if la == "" || lb == "" {
		// A name made only of ignored words ("Novel") is compared whole.
		la, lb = a, b
	}
	s := dice(la, lb)
	if !sameNumbers(numbers(a), numbers(b)) {
		s *= numberMismatch
	}
	return s
}

// Best is the best Similarity between any name in as and any in bs, which are raw (not normalized).
func Best(as, bs []string) float64 {
	na, nb := normalizeAll(as), normalizeAll(bs)
	best := 0.0
	for _, a := range na {
		for _, b := range nb {
			if s := Similarity(a, b); s > best {
				best = s
			}
		}
	}
	return best
}

func normalizeAll(names []string) []string {
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, n := range names {
		if v := Normalize(n); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// dice is the Sørensen–Dice coefficient over character pairs within words. Pairs work for every
// script: a Japanese title's pairs are pairs of its characters.
func dice(a, b string) float64 {
	if a == b {
		return 1
	}
	pa, pb := pairs(a), pairs(b)
	total := 0
	for _, n := range pa {
		total += n
	}
	for _, n := range pb {
		total += n
	}
	if total == 0 {
		return 0
	}
	shared := 0
	for p, n := range pa {
		shared += min(n, pb[p])
	}
	return 2 * float64(shared) / float64(total)
}

func pairs(s string) map[[2]rune]int {
	r := []rune(s)
	out := make(map[[2]rune]int, len(r))
	for i := 0; i+1 < len(r); i++ {
		if r[i] != ' ' && r[i+1] != ' ' {
			out[[2]rune{r[i], r[i+1]}]++
		}
	}
	return out
}
