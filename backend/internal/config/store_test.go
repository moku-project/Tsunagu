package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFileReplacesConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tsunagu.toml")
	s := &Store{path: path}
	if err := s.writeFileLocked([]byte("a = 1\n")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "a = 1\n" {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
}

func TestWriteFileSkipsReadOnlyConfig(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "tsunagu.toml")
	if err := os.WriteFile(path, []byte("a = 1\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })

	s := &Store{path: path}
	if err := s.writeFileLocked([]byte("a = 2\n")); err != nil {
		t.Fatalf("read-only config should be skipped, got %v", err)
	}
	if !s.readOnly {
		t.Fatal("readOnly not set")
	}
	if got, _ := os.ReadFile(path); string(got) != "a = 1\n" {
		t.Fatalf("read-only config changed: %q", got)
	}
}

// An environment override applies for the run but must never be written back over the file's
// value: the desktop app used to pin TSUNAGU_ADDR, and every start rewrote http_addr to loopback.
func TestEnvOverrideNotWrittenToFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tsunagu.toml")
	if err := os.WriteFile(path, []byte("http_addr = \":6007\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TSUNAGU_ADDR", "127.0.0.1:6007")
	t.Setenv("TSUNAGU_SYNC_ADDR", "")

	c, _, active, err := Load(Options{ConfigPath: path, DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != "127.0.0.1:6007" || c.SyncAddr != "" {
		t.Fatalf("override not applied for this run: http %q sync %q", c.HTTPAddr, c.SyncAddr)
	}
	s := &Store{cfg: c, path: path, active: active}
	if err := s.regenerateLocked(); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	for _, want := range []string{
		"http_addr = \":6007\"",
		"# TSUNAGU_ADDR overrides this right now (127.0.0.1:6007).",
		"sync_addr = \":6008\"",
		"# TSUNAGU_SYNC_ADDR overrides this right now ().",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("tsunagu.toml lacks %q:\n%s", want, out)
		}
	}

	// Without the variable, the next start uses the file's value again.
	os.Unsetenv("TSUNAGU_ADDR")
	os.Unsetenv("TSUNAGU_SYNC_ADDR")
	c2, _, _, err := Load(Options{ConfigPath: path, DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if c2.HTTPAddr != ":6007" {
		t.Fatalf("next start got %q, want the file's :6007", c2.HTTPAddr)
	}
}
