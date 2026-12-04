package image

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func ExtFromContentType(ct string) string {
	switch {
	case strings.Contains(ct, "png"):
		return ".png"
	case strings.Contains(ct, "webp"):
		return ".webp"
	case strings.Contains(ct, "gif"):
		return ".gif"
	default:
		return ".jpg"
	}
}

func DownloadToFile(url, destDir, destName string) (string, error) {
	return DownloadToFileWith(&http.Client{Timeout: 15 * time.Second}, url, destDir, destName)
}

func DownloadToFileWith(client *http.Client, url, destDir, destName string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("fetching %s: %w", url, err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetching %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetching %s: status %d", url, resp.StatusCode)
	}
	// Bot checks such as DDoS-Guard answer 200 with an HTML page; caching that would serve it as the cover forever.
	body := bufio.NewReader(resp.Body)
	if head, _ := body.Peek(512); IsWebPage(head) {
		return "", fmt.Errorf("fetching %s: got a web page, not an image", url)
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("creating dir %s: %w", destDir, err)
	}

	ext := ExtFromContentType(resp.Header.Get("Content-Type"))
	path := filepath.Join(destDir, destName+ext)
	if err := writeAtomic(path, io.LimitReader(body, MaxImageBytes+1)); err != nil {
		return "", err
	}
	return path, nil
}

// IsWebPage reports whether b sniffs as HTML. Only HTML: SVG covers sniff as XML or plain text and are real images.
func IsWebPage(b []byte) bool {
	return len(b) > 0 && strings.HasPrefix(http.DetectContentType(b), "text/html")
}

func SaveBytesToFile(data []byte, contentType, destDir, destName string) (string, error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("creating dir %s: %w", destDir, err)
	}
	path := filepath.Join(destDir, destName+ExtFromContentType(contentType))
	if err := writeAtomic(path, bytes.NewReader(data)); err != nil {
		return "", err
	}
	return path, nil
}

func ClearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("reading dir %s: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return fmt.Errorf("removing %s: %w", e.Name(), err)
		}
	}
	return nil
}

// MaxImageBytes caps a downloaded image; anything larger is refused rather
// than written to disk.
const MaxImageBytes = 32 << 20

var errTooLarge = errors.New("image is larger than the size limit")

var imageExts = []string{".jpg", ".png", ".webp", ".gif"}

// writeAtomic writes r to a temporary file next to path and renames it into
// place, so a reader never sees a half-written image and a failed download
// leaves the old one. It also removes the same image saved under another
// extension, which would otherwise linger.
func writeAtomic(path string, r io.Reader) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.part")
	if err != nil {
		return fmt.Errorf("creating file %s: %w", path, err)
	}
	tmp := f.Name()
	n, err := io.Copy(f, r)
	if err == nil && n > MaxImageBytes {
		err = errTooLarge
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("writing file %s: %w", path, err)
	}
	base := strings.TrimSuffix(path, filepath.Ext(path))
	for _, ext := range imageExts {
		if other := base + ext; other != path {
			_ = os.Remove(other)
		}
	}
	return nil
}

// Cached returns the image saved as destName in dir if it is younger than
// maxAge.
func Cached(dir, destName string, maxAge time.Duration) (string, bool) {
	for _, ext := range imageExts {
		p := filepath.Join(dir, destName+ext)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && time.Since(st.ModTime()) < maxAge {
			return p, true
		}
	}
	return "", false
}

// PruneDir deletes files in dir (not subfolders) last written more than
// maxAge ago, along with temporary files left by interrupted writes.
func PruneDir(dir string, maxAge time.Duration) (removed int, err error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		stalePart := strings.HasSuffix(e.Name(), ".part") && time.Since(info.ModTime()) > time.Hour
		if info.ModTime().Before(cutoff) || stalePart {
			if os.Remove(filepath.Join(dir, e.Name())) == nil {
				removed++
			}
		}
	}
	return removed, nil
}
