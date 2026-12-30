package titles

import "testing"

func TestStatusStoresOneSpellingOfEach(t *testing.T) {
	for in, want := range map[string]string{
		"On Hiatus": "Hiatus", "HIATUS": "Hiatus", "on_hiatus": "Hiatus",
		"Publishing Finished": "Completed", "FINISHED": "Completed",
		"releasing": "Ongoing", "Abandoned": "Cancelled", "canceled": "Cancelled",
		"NOT_YET_RELEASED": "Upcoming", "Unknown": "", "  ": "", "Season Break": "Season Break",
	} {
		if got := Status(in); got != want {
			t.Errorf("Status(%q) = %q, want %q", in, got, want)
		}
	}
}
