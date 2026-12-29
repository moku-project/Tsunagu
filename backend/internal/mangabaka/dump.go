package mangabaka

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"tsunagu/backend/internal/hostinfo"
)

const (
	manifestURL = "https://api.mangabaka.org/v2/database/manifest.json"
	fileBase    = "https://api.mangabaka.org/v2/database/"

	// maxDownload is how long the download may take; a slower connection is left alone.
	maxDownload = 5 * time.Minute
	// probeTime is how long the download runs before its speed is judged.
	probeTime = 10 * time.Second
	// checkEvery is how often a running download checks the connection.
	checkEvery = 2 * time.Second
	// The unpacked dump is about 600 MB; this only stops a broken stream filling the disk.
	maxDumpBytes = 8 << 30
)

var (
	ErrMetered = errors.New("the connection is metered")
	ErrSlow    = errors.New("the connection is too slow to finish the download in time")
	ErrNoSpace = errors.New("there isn't enough free disk space")
)

type dumpFile struct {
	url  string
	sum  string
	size int64
}

type manifest struct {
	Days []struct {
		Date          string `json:"date"`
		SchemaVersion string `json:"schema_version"`
		Files         []struct {
			Format string `json:"format"`
			File   string `json:"file"`
			Size   int64  `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	} `json:"days"`
}

func latestDump(ctx context.Context, client *http.Client) (dumpFile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return dumpFile{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return dumpFile{}, fmt.Errorf("reach MangaBaka: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return dumpFile{}, fmt.Errorf("fetch the MangaBaka manifest: HTTP %d", resp.StatusCode)
	}
	var m manifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return dumpFile{}, fmt.Errorf("read the MangaBaka manifest: %w", err)
	}
	if f, ok := newest(m); ok {
		return f, nil
	}
	return dumpFile{}, errors.New("MangaBaka lists no dump this server can read")
}

// newest picks the latest dump this server can read, by date, whatever order the manifest lists them in.
func newest(m manifest) (dumpFile, bool) {
	var best dumpFile
	var bestDate string
	for _, d := range m.Days {
		if !strings.HasPrefix(d.SchemaVersion, "2.") || d.Date <= bestDate {
			continue
		}
		for _, f := range d.Files {
			if f.Format == "tar.zst" {
				best, bestDate = dumpFile{url: fileBase + f.File, sum: f.SHA256, size: f.Size}, d.Date
			}
		}
	}
	return best, bestDate != ""
}

// watch says what a download gives up on.
type watch struct {
	metered bool
	speed   bool
}

// guard stops a download once the connection turns metered, or when it's too slow to finish within maxDownload.
type guard struct {
	r         io.Reader
	w         watch
	size      int64
	read      int64
	start     time.Time
	lastCheck time.Time
	metered   func() bool
}

func (g *guard) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	g.read += int64(n)
	if now := time.Now(); err == nil && now.Sub(g.lastCheck) >= checkEvery {
		g.lastCheck = now
		err = g.check(now)
	}
	return n, err
}

func (g *guard) check(now time.Time) error {
	if g.w.metered {
		if g.metered() {
			return ErrMetered
		}
	}
	elapsed := now.Sub(g.start)
	if !g.w.speed || elapsed < probeTime || g.size <= 0 {
		return nil
	}
	if g.read == 0 {
		return ErrSlow
	}
	left := time.Duration(float64(g.size-g.read) / float64(g.read) * float64(elapsed))
	if elapsed+left > maxDownload {
		return ErrSlow
	}
	return nil
}

// download unpacks the dump's database straight from the stream, so the archive never touches the disk,
// and checks the archive against its checksum.
func download(ctx context.Context, client *http.Client, f dumpFile, dest string, w watch) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download the MangaBaka dump: HTTP %d", resp.StatusCode)
	}
	now := time.Now()
	g := &guard{r: resp.Body, w: w, size: f.size, start: now, lastCheck: now, metered: meteredNow}
	hash := sha256.New()
	body := io.TeeReader(g, hash)
	// One goroutine, so everything the decoder reads has gone through the hash before the rest is drained.
	dec, err := zstd.NewReader(body, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return err
	}
	found, err := extract(tar.NewReader(dec), "series.sqlite", dest)
	dec.Close()
	if err != nil {
		return err
	}
	if !found {
		return errors.New("the MangaBaka dump has no series.sqlite")
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != f.sum {
		return fmt.Errorf("the MangaBaka dump's checksum is %s, want %s", got, f.sum)
	}
	return nil
}

func extract(tr *tar.Reader, name, dest string) (bool, error) {
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if h.Name != name {
			continue
		}
		f, err := os.Create(dest)
		if err != nil {
			return false, err
		}
		n, err := io.Copy(f, io.LimitReader(tr, maxDumpBytes+1))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil && n > maxDumpBytes {
			err = errors.New("the MangaBaka dump's database is too large")
		}
		return err == nil, err
	}
}

// meteredNow reports whether to treat the connection as metered. Android can't tell this server, so there it's assumed.
func meteredNow() bool {
	m, known := hostinfo.Metered()
	return m || (!known && runtime.GOOS == "android")
}
