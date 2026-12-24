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

// noLister hides every method that isn't part of Service.
type noLister struct{ Service }

func TestCapabilities(t *testing.T) {
	mal := NewMAL(MALConfig{})
	for _, s := range []Service{mal, NewAniList("")} {
		if _, ok := s.(LibraryLister); !ok {
			t.Errorf("%s should be a LibraryLister", s.Name())
		}
	}
	if _, ok := Service(noLister{mal}).(LibraryLister); ok {
		t.Error("a tracker without ListLibrary shouldn't be a LibraryLister")
	}
}
