package graph

import (
	"slices"
	"testing"

	"tsunagu/backend/internal/tracker"
)

func TestTrackerLibraryStatuses(t *testing.T) {
	got, err := trackerLibraryStatuses([]string{"CURRENT"}, []int32{3, 6})
	if err != nil || !slices.Equal(got, []tracker.Status{tracker.StatusCompleted, tracker.StatusRereading}) {
		t.Errorf("status values should win over legacy words: %v, %v", got, err)
	}
	got, err = trackerLibraryStatuses([]string{"CURRENT", "paused"}, nil)
	if err != nil || !slices.Equal(got, []tracker.Status{tracker.StatusReading, tracker.StatusOnHold}) {
		t.Errorf("legacy words: %v, %v", got, err)
	}
	if got, err := trackerLibraryStatuses(nil, nil); err != nil || len(got) != 0 {
		t.Errorf("no filter should mean every status: %v, %v", got, err)
	}
	if _, err := trackerLibraryStatuses(nil, []int32{0}); err == nil {
		t.Error("status value 0 should be rejected")
	}
	if _, err := trackerLibraryStatuses([]string{"reading"}, nil); err == nil {
		t.Error("non-AniList words should be rejected")
	}
}
