package tracker

import "testing"

func TestLegacyStatus(t *testing.T) {
	for _, s := range AllStatuses {
		got, ok := LegacyStatus(statusToAniList(s))
		if !ok || got != s {
			t.Errorf("LegacyStatus(%q) = %v, %v; want %v", statusToAniList(s), got, ok, s)
		}
	}
	if got, ok := LegacyStatus(" current "); !ok || got != StatusReading {
		t.Errorf("LegacyStatus should ignore case and spaces, got %v, %v", got, ok)
	}
	if _, ok := LegacyStatus("watching"); ok {
		t.Error("LegacyStatus should only read AniList words")
	}
}

func TestCapabilities(t *testing.T) {
	mal := NewMAL(MALConfig{})
	if _, ok := Service(mal).(LibraryLister); ok {
		t.Error("MAL can't list a library yet, so it shouldn't be a LibraryLister")
	}
	if _, ok := Service(NewAniList("")).(LibraryLister); !ok {
		t.Error("AniList should be a LibraryLister")
	}
}
