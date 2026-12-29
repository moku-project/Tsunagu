package anilist

import "testing"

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
