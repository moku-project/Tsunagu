package image

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDownloadToFileRejectsWebPages(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		if r.URL.Path == "/challenge" {
			_, _ = w.Write([]byte("<!doctype html><html><body>Checking that you're not a bot...</body></html>"))
			return
		}
		_, _ = w.Write(png)
	}))
	defer srv.Close()

	dir := t.TempDir()
	if _, err := DownloadToFile(srv.URL+"/challenge", dir, "a"); err == nil {
		t.Fatal("a bot-check page was saved as a cover")
	}
	if _, err := DownloadToFile(srv.URL+"/cover", dir, "b"); err != nil {
		t.Fatalf("real image rejected: %v", err)
	}
}

func TestSVGCoversAreNotWebPages(t *testing.T) {
	for _, svg := range []string{`<svg xmlns="http://www.w3.org/2000/svg"></svg>`, `<?xml version="1.0"?><svg></svg>`} {
		if IsWebPage([]byte(svg)) {
			t.Errorf("%q was taken for a web page", svg)
		}
	}
}

func TestDownloadToFileCapsSize(t *testing.T) {
	big := make([]byte, MaxImageBytes+10)
	copy(big, "\x89PNG\r\n\x1a\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(big)
	}))
	defer srv.Close()
	dir := t.TempDir()
	if _, err := DownloadToFile(srv.URL, dir, "big"); err == nil {
		t.Fatal("an image over the size limit was saved")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("left files behind: %v", entries)
	}
}

func TestCachedAndPrune(t *testing.T) {
	dir := t.TempDir()
	if _, err := SaveBytesToFile([]byte("img"), "image/png", dir, "a"); err != nil {
		t.Fatal(err)
	}
	if p, ok := Cached(dir, "a", time.Hour); !ok || filepath.Base(p) != "a.png" {
		t.Fatalf("Cached = %q, %v", p, ok)
	}
	// Saving it again as webp replaces the png.
	if _, err := SaveBytesToFile([]byte("img"), "image/webp", dir, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.png")); !os.IsNotExist(err) {
		t.Fatal("the old copy under another extension lingers")
	}

	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "a.webp"), old, old)
	if _, ok := Cached(dir, "a", 24*time.Hour); ok {
		t.Fatal("a stale copy was reported fresh")
	}
	if _, err := SaveBytesToFile([]byte("img"), "image/jpeg", dir, "b"); err != nil {
		t.Fatal(err)
	}
	n, err := PruneDir(dir, 24*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("PruneDir = %d, %v; want 1 removed", n, err)
	}
	if _, ok := Cached(dir, "b", time.Hour); !ok {
		t.Fatal("a fresh image was pruned")
	}
}
