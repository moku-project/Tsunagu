package webui

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	assetPrefix   = "moku-webui-"
	assetSuffix   = ".zip"
	currentFile   = "current"
	checkedFile   = "last-check" // when releases were last checked, so a restart doesn't check again
	checkInterval = 24 * time.Hour
	retryInterval = time.Hour

	maxZipBytes       = 200 << 20
	maxExtractedBytes = 500 << 20
	maxFiles          = 20000
)

var safeVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]*$`)

type Options struct {
	// Root is where managed builds are installed, one folder per version.
	Root string
	// CustomDir, when set, is a build to serve as-is; nothing is downloaded.
	CustomDir string
	// Repo is the GitHub owner/name whose releases carry moku-webui-<version>.zip.
	Repo string
	// MinVersion is the oldest WebUI release this server works with; older ones are never installed.
	MinVersion string
	Enabled    func() bool
	AutoUpdate func() bool
	UserAgent  string
	Client     *http.Client
	// APIBase overrides https://api.github.com (tests).
	APIBase string
}

// Status describes what is being served and how the last update went.
type Status struct {
	Enabled     bool
	Custom      bool
	Version     string
	Latest      string
	Updating    bool
	LastChecked time.Time
	Error       string
}

type site struct {
	files   fs.FS
	version string
}

type Manager struct {
	opt    Options
	served atomic.Pointer[site]
	wake   chan struct{}
	update sync.Mutex // one check or install at a time

	mu sync.Mutex
	st Status
}

func New(opt Options) *Manager {
	if opt.Client == nil {
		opt.Client = &http.Client{Timeout: 5 * time.Minute}
	}
	if opt.APIBase == "" {
		opt.APIBase = "https://api.github.com"
	}
	if opt.Enabled == nil {
		opt.Enabled = func() bool { return false }
	}
	if opt.AutoUpdate == nil {
		opt.AutoUpdate = func() bool { return true }
	}
	m := &Manager{opt: opt, wake: make(chan struct{}, 1)}
	m.st.Custom = opt.CustomDir != ""
	if m.st.Custom {
		if s, err := openSite(opt.CustomDir, ""); err != nil {
			m.st.Error = fmt.Sprintf("custom WebUI in %s: %v", opt.CustomDir, err)
		} else {
			m.served.Store(s)
		}
	} else {
		if b, err := os.ReadFile(filepath.Join(opt.Root, checkedFile)); err == nil {
			m.st.LastChecked, _ = time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
		}
		if v, err := os.ReadFile(filepath.Join(opt.Root, currentFile)); err == nil {
			version := strings.TrimSpace(string(v))
			if m.compatible(version) {
				if s, err := openSite(filepath.Join(opt.Root, version), version); err == nil {
					m.served.Store(s)
					m.st.Version = version
				}
			}
		}
	}
	return m
}

func openSite(dir, version string) (*site, error) {
	files := os.DirFS(dir)
	if _, err := fs.Stat(files, "index.html"); err != nil {
		return nil, errors.New("no index.html")
	}
	return &site{files: files, version: version}, nil
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.st
	st.Enabled = m.opt.Enabled()
	return st
}

func (m *Manager) setStatus(fn func(*Status)) {
	m.mu.Lock()
	fn(&m.st)
	m.mu.Unlock()
}

// Reconfigure wakes the background loop after a WebUI setting changes.
func (m *Manager) Reconfigure(context.Context) {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Run installs the WebUI when it's enabled and missing, and checks for updates daily.
func (m *Manager) Run(ctx context.Context) {
	if m.opt.CustomDir != "" {
		return
	}
	for {
		wait := checkInterval
		if m.opt.Enabled() {
			st := m.Status()
			due := st.Version == "" || (m.opt.AutoUpdate() && time.Since(st.LastChecked) >= checkInterval)
			if due {
				if _, err := m.Update(ctx); err != nil {
					log.Printf("webui: %v", err)
				}
			} else if left := checkInterval - time.Since(st.LastChecked); left > 0 {
				wait = left
			}
			if st := m.Status(); st.Version == "" || st.Error != "" {
				wait = retryInterval
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-time.After(wait):
		}
	}
}

// Update checks Moku's releases and installs the newest WebUI if it isn't the one being served.
func (m *Manager) Update(ctx context.Context) (Status, error) {
	if m.opt.CustomDir != "" {
		return m.Status(), errors.New("a custom WebUI is configured (webui_dir); Tsunagu doesn't update it")
	}
	m.update.Lock()
	defer m.update.Unlock()
	m.setStatus(func(s *Status) { s.Updating = true })
	err := m.updateLocked(ctx)
	if err == nil {
		_ = os.WriteFile(filepath.Join(m.opt.Root, checkedFile), []byte(time.Now().Format(time.RFC3339)), 0o644)
	}
	m.setStatus(func(s *Status) {
		s.Updating = false
		s.LastChecked = time.Now()
		s.Error = ""
		if err != nil {
			s.Error = err.Error()
		}
	})
	return m.Status(), err
}

func (m *Manager) updateLocked(ctx context.Context) error {
	rel, err := m.latestRelease(ctx)
	if err != nil {
		return err
	}
	m.setStatus(func(s *Status) { s.Latest = rel.version })
	if cur := m.served.Load(); cur != nil && !versionLess(cur.version, rel.version) {
		return nil // never downgrade
	}
	if err := m.install(ctx, rel); err != nil {
		return fmt.Errorf("installing WebUI %s: %w", rel.version, err)
	}
	log.Printf("webui: installed Moku WebUI %s", rel.version)
	return nil
}

type release struct {
	version string
	url     string
	size    int64
	sha256  string
}

func (m *Manager) latestRelease(ctx context.Context) (release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/releases?per_page=30", strings.TrimRight(m.opt.APIBase, "/"), m.opt.Repo), nil)
	if err != nil {
		return release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	m.setUA(req)
	res, err := m.opt.Client.Do(req)
	if err != nil {
		return release{}, fmt.Errorf("checking for WebUI releases: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return release{}, fmt.Errorf("checking for WebUI releases: GitHub answered %s", res.Status)
	}
	var rels []struct {
		Draft      bool `json:"draft"`
		Prerelease bool `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&rels); err != nil {
		return release{}, fmt.Errorf("reading WebUI releases: %w", err)
	}
	// The highest stable version that ships a WebUI and works with this server wins.
	var best release
	for _, r := range rels {
		if r.Draft || r.Prerelease {
			continue
		}
		for _, a := range r.Assets {
			if !strings.HasPrefix(a.Name, assetPrefix) || !strings.HasSuffix(a.Name, assetSuffix) {
				continue
			}
			version := strings.TrimSuffix(strings.TrimPrefix(a.Name, assetPrefix), assetSuffix)
			if !m.compatible(version) || (best.version != "" && !versionLess(best.version, version)) {
				continue
			}
			best = release{version: version, url: a.URL, size: a.Size, sha256: strings.TrimPrefix(a.Digest, "sha256:")}
		}
	}
	if best.version == "" {
		need := ""
		if m.opt.MinVersion != "" {
			need = fmt.Sprintf(" (this Tsunagu needs %s or newer)", m.opt.MinVersion)
		}
		return release{}, fmt.Errorf("no %s release has a WebUI for this Tsunagu yet%s", m.opt.Repo, need)
	}
	return best, nil
}

// compatible reports whether a WebUI version is one this server can serve.
func (m *Manager) compatible(version string) bool {
	return safeVersion.MatchString(version) && (m.opt.MinVersion == "" || !versionLess(version, m.opt.MinVersion))
}

func versionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(as), len(bs)); i++ {
		x, y := "0", "0"
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		switch {
		case xerr == nil && yerr == nil && xn != yn:
			return xn < yn
		case (xerr != nil || yerr != nil) && x != y:
			return x < y
		}
	}
	return false
}

func (m *Manager) setUA(req *http.Request) {
	if m.opt.UserAgent != "" {
		req.Header.Set("User-Agent", m.opt.UserAgent)
	}
}

func (m *Manager) install(ctx context.Context, rel release) error {
	if err := os.MkdirAll(m.opt.Root, 0o755); err != nil {
		return err
	}
	zipPath, err := m.download(ctx, rel)
	if err != nil {
		return err
	}
	defer os.Remove(zipPath)

	staging, err := os.MkdirTemp(m.opt.Root, ".incoming-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	top, err := extract(zipPath, staging)
	if err != nil {
		return err
	}

	dest := filepath.Join(m.opt.Root, rel.version)
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := os.Rename(top, dest); err != nil {
		return err
	}
	s, err := openSite(dest, rel.version)
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(m.opt.Root, currentFile), []byte(rel.version+"\n")); err != nil {
		return err
	}
	prev := m.served.Swap(s)
	m.setStatus(func(st *Status) { st.Version = rel.version })
	keep := map[string]bool{rel.version: true}
	if prev != nil {
		keep[prev.version] = true
	}
	m.prune(keep)
	return nil
}

func (m *Manager) download(ctx context.Context, rel release) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.url, nil)
	if err != nil {
		return "", err
	}
	m.setUA(req)
	res, err := m.opt.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("downloading: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading: %s", res.Status)
	}
	f, err := os.CreateTemp(m.opt.Root, ".download-*.zip")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, maxZipBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	fail := func(e error) (string, error) { os.Remove(f.Name()); return "", e }
	switch {
	case err != nil:
		return fail(fmt.Errorf("downloading: %w", err))
	case n > maxZipBytes:
		return fail(fmt.Errorf("download is larger than %d MB", maxZipBytes>>20))
	case rel.size > 0 && n != rel.size:
		return fail(fmt.Errorf("download is %d bytes, release says %d", n, rel.size))
	case rel.sha256 != "" && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), rel.sha256):
		return fail(errors.New("download doesn't match the release's sha256 digest"))
	}
	return f.Name(), nil
}

func extract(zipPath, dir string) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("opening download: %w", err)
	}
	defer zr.Close()
	if len(zr.File) > maxFiles {
		return "", fmt.Errorf("archive has more than %d files", maxFiles)
	}
	var total int64
	for _, zf := range zr.File {
		name := path.Clean(strings.ReplaceAll(zf.Name, `\`, "/"))
		if name == "." || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return "", fmt.Errorf("archive entry %q escapes the folder", zf.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", err
			}
			continue
		}
		if !zf.Mode().IsRegular() {
			continue // no symlinks or devices
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		n, err := writeEntry(zf, target, maxExtractedBytes-total)
		if err != nil {
			return "", err
		}
		total += n
	}
	if _, err := os.Stat(filepath.Join(dir, "index.html")); err == nil {
		return dir, nil
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) == 1 && entries[0].IsDir() {
		inner := filepath.Join(dir, entries[0].Name())
		if _, err := os.Stat(filepath.Join(inner, "index.html")); err == nil {
			return inner, nil
		}
	}
	return "", errors.New("archive has no index.html")
}

func writeEntry(zf *zip.File, target string, budget int64) (int64, error) {
	rc, err := zf.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(rc, budget+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > budget {
		err = fmt.Errorf("archive unpacks to more than %d MB", maxExtractedBytes>>20)
	}
	return n, err
}

func writeAtomic(name string, data []byte) error {
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// prune removes installed versions other than keep, and leftovers from interrupted installs.
func (m *Manager) prune(keep map[string]bool) {
	entries, err := os.ReadDir(m.opt.Root)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if name == currentFile || keep[name] {
			continue
		}
		if e.IsDir() && (safeVersion.MatchString(name) || strings.HasPrefix(name, ".incoming-")) ||
			strings.HasPrefix(name, ".download-") {
			_ = os.RemoveAll(filepath.Join(m.opt.Root, name))
		}
	}
}
