package graph

import (
	"path/filepath"
	"testing"
)

func TestNearestExistingClimbsToAFolderThatExists(t *testing.T) {
	root := t.TempDir()
	if got := nearestExisting(filepath.Join(root, "not", "made", "yet")); got != root {
		t.Fatalf("nearestExisting = %q, want %q", got, root)
	}
	if got := nearestExisting(root); got != root {
		t.Fatalf("nearestExisting = %q, want %q", got, root)
	}
}
