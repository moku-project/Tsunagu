package chapternum

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

var regexes = []*regexp.Regexp{

	regexp.MustCompile(`(?i)(?:chapter|episode)\W*([0-9]+(?:\.[0-9]+)?)`),

	regexp.MustCompile(`(?i)\b(?:chap|ch|ep|#)\W*([0-9]+(?:\.[0-9]+)?)`),

	regexp.MustCompile(`^\s*([0-9]+(?:\.[0-9]+)?)\b`),
}

func FromTitle(title string) float64 {
	t := strings.TrimSpace(title)
	for _, re := range regexes {
		if m := re.FindStringSubmatch(t); m != nil {
			if f, err := strconv.ParseFloat(m[1], 64); err == nil && f > 0 {
				return Round(f)
			}
		}
	}
	return 0
}

// Undoes Kotlin Float->Double noise (19.1 -> 19.100000381...) before persisting.
func Round(num float64) float64 {
	return math.Round(num*100) / 100
}

func Resolve(num float64, title string) float64 {
	if num > 0 {
		return Round(num)
	}
	return FromTitle(title)
}
