package rest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	goimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The shared fetch ran on the first caller's context, so when that caller
// gave up every other caller waiting on the same page failed with it.
func TestSharedImageFetchOutlivesFirstCaller(t *testing.T) {
	key := "test\x00https://example.com/p1.jpg"
	started := make(chan struct{})
	release := make(chan struct{})
	fetch := func(ctx context.Context) ([]byte, string, error) {
		close(started)
		select {
		case <-release:
			return []byte("page"), "image/jpeg", nil
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}

	first, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, _, err := sharedImageFetch(first, key, fetch)
		firstErr <- err
	}()
	<-started

	second := make(chan []byte, 1)
	go func() {
		data, _, _ := sharedImageFetch(context.Background(), key, fetch)
		second <- data
	}()
	time.Sleep(20 * time.Millisecond) // let the second caller join
	cancel()
	if err := <-firstErr; err == nil {
		t.Fatal("the first caller should stop waiting when its context ends")
	}
	close(release)
	select {
	case data := <-second:
		if string(data) != "page" {
			t.Fatalf("second caller got %q, want the page", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second caller never got the page")
	}
	mangaImages.clear()
}

// The /proxy/img cache was written on every request and never read.
func TestRemoteImageServedFromFreshCache(t *testing.T) {
	dir := t.TempDir()
	h := &RemoteCoverProxyHandler{CoverCacheDir: dir, lastPrune: time.Now()}
	u := "https://images.example.com/cover.png"
	sum := sha256.Sum256([]byte(u))
	if err := os.WriteFile(filepath.Join(dir, hex.EncodeToString(sum[:])+".png"), []byte("\x89PNG\r\n\x1a\ncached"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/proxy/img/"+base64.URLEncoding.EncodeToString([]byte(u)), nil))
	if rec.Code != http.StatusOK || !strings.HasSuffix(rec.Body.String(), "cached") {
		t.Fatalf("status %d body %q; want the cached copy without fetching", rec.Code, rec.Body.String())
	}
}

// ?w= serves a resized copy of a cached cover and keeps the original for full-size requests.
func TestRemoteImageServedAtRequestedWidth(t *testing.T) {
	dir := t.TempDir()
	h := &RemoteCoverProxyHandler{CoverCacheDir: dir, lastPrune: time.Now()}
	u := "https://images.example.com/big.png"
	sum := sha256.Sum256([]byte(u))
	var buf bytes.Buffer
	if err := png.Encode(&buf, goimage.NewGray(goimage.Rect(0, 0, 900, 1200))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hex.EncodeToString(sum[:])+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	get := func(query string) goimage.Config {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/proxy/img/"+base64.URLEncoding.EncodeToString([]byte(u))+query, nil))
		cfg, _, err := goimage.DecodeConfig(rec.Body)
		if rec.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: status %d, %v", query, rec.Code, err)
		}
		return cfg
	}
	if cfg := get("?w=300"); cfg.Width != 384 || cfg.Height != 512 {
		t.Fatalf("?w=300 gave %dx%d, want 384x512", cfg.Width, cfg.Height)
	}
	if cfg := get(""); cfg.Width != 900 {
		t.Fatalf("no width gave %d wide, want the 900 wide original", cfg.Width)
	}
}
