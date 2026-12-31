package tracker

import "testing"

func TestAniListStatusRoundTrip(t *testing.T) {
	for _, s := range AllStatuses {
		if got := statusFromAniList(statusToAniList(s)); got != s {
			t.Errorf("%q read back as %v, want %v", statusToAniList(s), got, s)
		}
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
