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

var roman = map[string]string{"ii": "2", "iii": "3", "iv": "4", "vi": "6", "vii": "7", "viii": "8", "ix": "9"}

var digits = regexp.MustCompile(`[0-9]+`)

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

const numberMismatch = 0.6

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
