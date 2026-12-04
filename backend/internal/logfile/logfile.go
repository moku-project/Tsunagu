// Package logfile is a log file that rotates itself by size: once it would
// grow past its limit it is renamed to <name>.old (replacing the previous
// one) and a fresh file is started, so a long-running server never fills the
// disk with its log.
package logfile

import (
	"os"
	"sync"
)

// DefaultMaxBytes is the size at which the log rotates.
const DefaultMaxBytes = 10 << 20

type Writer struct {
	path string
	max  int64
	perm os.FileMode

	mu   sync.Mutex
	f    *os.File
	size int64
}

// Open opens (or creates) path for appending, rotating it first if it is
// already over maxBytes.
func Open(path string, maxBytes int64, perm os.FileMode) (*Writer, error) {
	w := &Writer{path: path, max: maxBytes, perm: perm}
	if err := w.open(); err != nil {
		return nil, err
	}
	if w.size >= w.max {
		if err := w.rotate(); err != nil {
			w.f.Close()
			return nil, err
		}
	}
	return w, nil
}

func (w *Writer) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, w.perm)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	w.f, w.size = f, st.Size()
	return nil
}

func (w *Writer) rotate() error {
	if err := w.f.Close(); err != nil {
		return err
	}
	w.f = nil
	_ = os.Rename(w.path, w.path+".old") // on failure, carry on appending
	return w.open()
}

// Write appends p, rotating first if p would take the file past its limit.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	if w.size > 0 && w.size+int64(len(p)) > w.max {
		if err := w.rotate(); err != nil {
			if w.f == nil {
				return 0, err
			}
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}
