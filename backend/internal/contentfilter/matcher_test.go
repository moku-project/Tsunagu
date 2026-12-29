package contentfilter

import "testing"

func TestGenreRulesMatchEverySpellingOfAGenre(t *testing.T) {
	m := buildMatcher([]Rule{{Field: "genre", Keyword: "Yaoi", BlockLevel: 1}})
	for _, genres := range [][]string{{"Boys' Love"}, {"Shounen Ai"}, {"yaoi"}} {
		if m.blockRank("", "", genres, nil, nil) == 0 {
			t.Errorf("a yaoi rule let %q through", genres)
		}
	}
	if m.blockRank("", "", []string{"Romance"}, nil, nil) != 0 {
		t.Error("a yaoi rule blocked Romance")
	}
}
