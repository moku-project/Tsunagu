package outbound

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A server that sends headers and then stalls used to hang a download
// forever; http.DefaultClient has no timeouts at all.
func TestIdleReadTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	dest := filepath.Join(t.TempDir(), "file.bin")
	start := time.Now()
	err := DownloadFile(context.Background(), NewClient(300*time.Millisecond), srv.URL, dest)
	if err == nil {
		t.Fatal("expected the stalled download to fail")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("took %s to give up", time.Since(start))
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("a truncated file was left at the destination")
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatal("the partial file was left behind")
	}
}

func TestDownloadFileHonoursContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := DownloadFile(ctx, Client, srv.URL, filepath.Join(t.TempDir(), "f")); err == nil {
		t.Fatal("expected the cancelled download to fail")
	}
}

func TestDownloadFileWritesWholeBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "f")
	if err := DownloadFile(context.Background(), Client, srv.URL, dest); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "hello" {
		t.Fatalf("got %q", b)
	}
}
