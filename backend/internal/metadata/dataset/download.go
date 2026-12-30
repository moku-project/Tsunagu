package dataset

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"tsunagu/backend/internal/hostinfo"
	"tsunagu/backend/internal/metadata"
)

const (
	// maxDownload is how long a download may take; a slower connection is left alone.
	maxDownload = 5 * time.Minute
	// probeTime is how long a download runs before its speed is judged.
	probeTime = 10 * time.Second
	// checkEvery is how often a running download checks the connection.
	checkEvery = 2 * time.Second
)

var (
	errMetered = errors.New("the connection is metered")
	errSlow    = errors.New("the connection is too slow to finish the download in time")
	errNoSpace = errors.New("there isn't enough free disk space")
)

// watch says what a download gives up on.
type watch struct {
	metered bool
	speed   bool
}

// guard stops a download once the connection turns metered, or when it's too slow to finish within maxDownload.
type guard struct {
	r    io.Reader
	w    watch
	size int64
	read int64
	// got counts the bytes read for the importer's progress.
	got       *atomic.Int64
	start     time.Time
	lastCheck time.Time
	metered   func() bool
}

func (g *guard) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	g.read += int64(n)
	g.got.Add(int64(n))
	if now := time.Now(); err == nil && now.Sub(g.lastCheck) >= checkEvery {
		g.lastCheck = now
		err = g.check(now)
	}
	return n, err
}

func (g *guard) check(now time.Time) error {
	if g.w.metered && g.metered() {
		return errMetered
	}
	elapsed := now.Sub(g.start)
	if !g.w.speed || elapsed < probeTime || g.size <= 0 {
		return nil
	}
	if g.read == 0 {
		return errSlow
	}
	left := time.Duration(float64(g.size-g.read) / float64(g.read) * float64(elapsed))
	if elapsed+left > maxDownload {
		return errSlow
	}
	return nil
}

// fetch hands the file to unpack as it streams in, and checks its sum once all of it has gone through.
func fetch(ctx context.Context, client *http.Client, f metadata.File, w watch, got *atomic.Int64, unpack func(io.Reader) (metadata.Dump, error)) (metadata.Dump, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	now := time.Now()
	hash := sha256.New()
	body := io.TeeReader(&guard{r: resp.Body, w: w, size: f.Size, got: got, start: now, lastCheck: now, metered: meteredNow}, hash)
	d, err := unpack(body)
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		d.Close()
		return nil, err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); !strings.EqualFold(got, f.SHA256) {
		d.Close()
		return nil, fmt.Errorf("the checksum is %s, want %s", got, f.SHA256)
	}
	return d, nil
}

// meteredNow reports whether to treat the connection as metered. Android can't tell this server, so there it's assumed.
func meteredNow() bool {
	m, known := hostinfo.Metered()
	return m || (!known && runtime.GOOS == "android")
}
