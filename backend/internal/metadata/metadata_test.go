package metadata

import (
	"testing"

	"tsunagu/backend/internal/titlematch"
)

func cand(id string, names ...string) Candidate {
	c := Candidate{ProviderID: id}
	for _, n := range names {
		c.Names = append(c.Names, titlematch.Name{Text: n})
	}
	return c
}

func TestBestMatch(t *testing.T) {
	cands := []Candidate{
		cand("1", "Berserk"),
		cand("2", "Bleach"),
		cand("3", "Berserk of Gluttony", "Bōshoku no Berserk"),
	}

	got, score := bestMatch([]string{"Berserk"}, cands)
	if got.ProviderID != "1" || score < AutoApplyScore {
		t.Fatalf("exact title should win and auto-apply, got id=%s score=%.2f", got.ProviderID, score)
	}

	if _, score = bestMatch([]string{"One Piece"}, cands); score >= AutoApplyScore {
		t.Errorf("unrelated title should not auto-apply, score=%.2f", score)
	}
}

func TestBestMatchUsesEveryName(t *testing.T) {
	cands := []Candidate{cand("16498", "Attack on Titan", "Shingeki no Kyojin", "進撃の巨人")}
	// The display title matches nothing, but another source calls it by its romaji name.
	got, score := bestMatch([]string{"AoT", "Shingeki no Kyojin (Manga)"}, cands)
	if got.ProviderID != "16498" || score < AutoApplyScore {
		t.Errorf("a source's name should find the entry, got id=%s score=%.2f", got.ProviderID, score)
	}
}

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
