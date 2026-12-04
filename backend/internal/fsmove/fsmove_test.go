package fsmove

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRelate(t *testing.T) {
	tmp := t.TempDir()
	a := filepath.Join(tmp, "a")
	b := filepath.Join(tmp, "b")
	write(t, filepath.Join(a, "x"), "1")
	write(t, filepath.Join(b, "x"), "1")
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(a, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cases := []struct {
		x, y string
		want Relation
	}{
		{a, a, Same},
		{a, link, Same},
		{link, a, Same},
		{a, filepath.Join(a, "new"), Nested},
		{a, filepath.Join(link, "new", "deeper"), Nested},
		{filepath.Join(link, "x"), a, Nested},
		{a, b, Separate},
		{a, filepath.Join(tmp, "c"), Separate},
	}
	for _, c := range cases {
		got, err := Relate(c.x, c.y)
		if err != nil || got != c.want {
			t.Errorf("Relate(%s, %s) = %v, %v; want %v", c.x, c.y, got, err, c.want)
		}
	}
}

// A destination file of the same size but different content used to count as
// already copied; deleting the source then lost the only good copy.
func TestCopyTreeRecopiesSameSizeDifferentContent(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	dst := filepath.Join(tmp, "dst")
	write(t, filepath.Join(src, "p", "1.jpg"), "good")
	write(t, filepath.Join(dst, "p", "1.jpg"), "bad!")
	stamp := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(src, "p", "1.jpg"), stamp, stamp)
	_ = os.Chtimes(filepath.Join(dst, "p", "1.jpg"), stamp, stamp)

	copied, err := CopyTree(context.Background(), src, dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "p", "1.jpg")); string(b) != "good" {
		t.Fatalf("destination = %q, want the source's content", b)
	}
	if len(copied.Files) != 1 || copied.Bytes != 4 {
		t.Fatalf("copied = %+v", copied)
	}
}

func TestCopyTreeRefusesSameFile(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	write(t, filepath.Join(src, "1.jpg"), "data")
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(src, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	copied, err := CopyTree(context.Background(), src, link, nil)
	if err == nil {
		t.Fatal("expected copying a folder onto itself to fail")
	}
	if len(copied.Files) != 0 {
		t.Fatalf("files reported copied onto themselves: %v", copied.Files)
	}
}

func TestRemoveCopiedKeepsUncopiedFiles(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "root")
	a := filepath.Join(root, "t", "1.jpg")
	b := filepath.Join(root, "t", "2.jpg")
	empty := filepath.Join(root, "u", "v")
	write(t, a, "a")
	write(t, b, "b")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RemoveCopied(root, []string{a}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Fatal("copied file not removed")
	}
	if _, err := os.Stat(b); err != nil {
		t.Fatalf("uncopied file removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "u")); !os.IsNotExist(err) {
		t.Fatal("empty folders not removed")
	}
}
