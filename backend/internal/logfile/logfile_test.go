package logfile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The log was only checked for size at startup, so a server left running
// grew it without limit.
func TestRotatesWhileRunning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tsunagu.log")
	w, err := Open(path, 100, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	line := bytes.Repeat([]byte("x"), 30)
	for i := 0; i < 10; i++ {
		if _, err := w.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() > 100 {
		t.Fatalf("log is %d bytes, want at most 100 (err %v)", st.Size(), err)
	}
	old, err := os.Stat(path + ".old")
	if err != nil || old.Size() > 100 || old.Size() == 0 {
		t.Fatalf("backup: %v, %v", old, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 2 {
		t.Fatalf("want the log and one backup, got %d files", len(entries))
	}
}

func TestOpenRotatesOversizedLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tsunagu.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("y"), 200), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := Open(path, 100, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if st, _ := os.Stat(path); st.Size() != 0 {
		t.Fatalf("log not rotated on open: %d bytes", st.Size())
	}
}
