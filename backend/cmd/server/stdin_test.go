package main

import (
	"errors"
	"io"
	"testing"
	"time"
)

func TestWatchStdinFiresOnEOF(t *testing.T) {
	r, w := io.Pipe()
	done := watchStdin(r)
	if _, err := w.Write([]byte("data the app may send\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("fired while stdin was still open")
	case <-time.After(50 * time.Millisecond):
	}
	w.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("didn't fire when stdin closed")
	}
}

func TestWatchStdinFiresOnReadError(t *testing.T) {
	r, w := io.Pipe()
	done := watchStdin(r)
	w.CloseWithError(errors.New("broken pipe"))
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("didn't fire on a read error")
	}
}
