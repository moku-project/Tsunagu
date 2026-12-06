package titlematch

import "testing"

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Pokémon: Adventures!":                     "pokemon adventures",
		"ＯＮＥ ＰＩＥＣＥ":                                "one piece",
		"Mob Psycho 100 II":                        "mob psycho 100 2",
		"進撃の巨人":                                    "進撃の巨人",
		"나 혼자만 레벨업":                                "나 혼자만 레벨업",
		"Re:Zero − Starting Life in Another World": "re zero starting life in another world",
		"   ": "",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSimilarity(t *testing.T) {
	same := func(a, b string) float64 { return Similarity(Normalize(a), Normalize(b)) }
	if s := same("Pokémon", "Pokemon"); s != 1 {
		t.Errorf("accents: %v", s)
	}
	if s := same("進撃の巨人", "進撃の巨人"); s != 1 {
		t.Errorf("native titles: %v", s)
	}
	if s := same("Solo Leveling", "Solo Leveling: Ragnarok"); s > 0.87 {
		t.Errorf("a sequel with a different subtitle scored %v", s)
	}
	// A first season usually has no number; a second one does.
	if s := same("Attack on Titan", "Attack on Titan Season 2"); s >= 0.87 {
		t.Errorf("first and second season scored %v, enough to auto-match", s)
	}
	if s := same("Attack on Titan Season 1", "Attack on Titan"); s < 0.87 {
		t.Errorf("season 1 against the unnumbered title scored %v", s)
	}
	if s := same("Mob Psycho 100 II", "Mob Psycho 100 2"); s != 1 {
		t.Errorf("roman numeral against digits: %v", s)
	}
	if s := same("The Promised Neverland (Manga)", "Promised Neverland"); s != 1 {
		t.Errorf("format words and articles: %v", s)
	}
	if s := same("Kaguya-sama: Love is War", "Kaguya sama love is war"); s != 1 {
		t.Errorf("punctuation: %v", s)
	}
	if s := same("", "anything"); s != 0 {
		t.Errorf("empty name: %v", s)
	}
}

func TestBestUsesEveryName(t *testing.T) {
	work := []string{"Shingeki no Kyojin", "Attack on Titan", "進撃の巨人"}
	if s := Best([]string{"進撃の巨人"}, work); s != 1 {
		t.Errorf("native name against the work's names: %v", s)
	}
	if s := Best([]string{"attack on titan"}, work); s != 1 {
		t.Errorf("english name against the work's names: %v", s)
	}
	if s := Best(nil, work); s != 0 {
		t.Errorf("no names: %v", s)
	}
}
