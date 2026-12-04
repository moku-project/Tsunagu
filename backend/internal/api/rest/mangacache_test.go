package rest

import (
	"context"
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
