package webui

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeGitHub serves a releases listing and the assets it names.
type fakeGitHub struct {
	srv    *httptest.Server
	assets map[string][]byte // version -> zip
	digest map[string]string // version -> override digest ("" = correct one)
	order  []string          // newest first
	extra  []map[string]any  // releases listed before the real ones
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{assets: map[string][]byte{}, digest: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases"):
			rels := append([]map[string]any{}, f.extra...)
			for _, v := range f.order {
				sum := sha256.Sum256(f.assets[v])
				d := "sha256:" + hex.EncodeToString(sum[:])
				if o, ok := f.digest[v]; ok {
					d = o
				}
				rels = append(rels, map[string]any{"tag_name": "v" + v, "assets": []map[string]any{
					{"name": "Moku-" + v + ".AppImage", "browser_download_url": f.srv.URL + "/nope", "size": 1},
					{"name": "moku-webui-" + v + ".zip", "browser_download_url": f.srv.URL + "/dl/" + v, "size": len(f.assets[v]), "digest": d},
				}})
			}
			_ = json.NewEncoder(w).Encode(rels)
		case strings.HasPrefix(r.URL.Path, "/dl/"):
			_, _ = w.Write(f.assets[strings.TrimPrefix(r.URL.Path, "/dl/")])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) publish(version string, zipBytes []byte) {
	f.assets[version] = zipBytes
	f.order = append([]string{version}, f.order...)
}

func newManaged(t *testing.T, gh *fakeGitHub) (*Manager, string) {
	root := filepath.Join(t.TempDir(), "webui")
	return New(Options{Root: root, Repo: "moku-project/Moku", APIBase: gh.srv.URL,
		Enabled: func() bool { return true }}), root
}

func get(h http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestInstallUpdateAndPrune(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("0.16.0", zipOf(t, map[string]string{"index.html": "v16", "_app/immutable/a.js": "a"}))
	m, root := newManaged(t, gh)

	if rec := get(m, http.MethodGet, "/"); !strings.Contains(rec.Body.String(), "setting up") {
		t.Fatalf("before install, / = %q", rec.Body.String())
	}
	st, err := m.Update(context.Background())
	if err != nil || st.Version != "0.16.0" || st.Latest != "0.16.0" || st.Error != "" {
		t.Fatalf("first install: %+v, %v", st, err)
	}
	if rec := get(m, http.MethodGet, "/library"); rec.Body.String() != "v16" {
		t.Fatalf("after install, /library = %q", rec.Body.String())
	}

	// Nothing new: no download, same build.
	if st, _ := m.Update(context.Background()); st.Version != "0.16.0" {
		t.Fatalf("no-op update changed version: %+v", st)
	}

	gh.publish("0.17.0", zipOf(t, map[string]string{"index.html": "v17"}))
	gh.publish("0.18.0", zipOf(t, map[string]string{"index.html": "v18"}))
	if _, err := m.Update(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec := get(m, http.MethodGet, "/"); rec.Body.String() != "v18" {
		t.Fatalf("after update, / = %q", rec.Body.String())
	}
	cur, _ := os.ReadFile(filepath.Join(root, "current"))
	if strings.TrimSpace(string(cur)) != "0.18.0" {
		t.Fatalf("current file = %q", cur)
	}
	// The previous build stays for a rollback; older ones go.
	if _, err := os.Stat(filepath.Join(root, "0.16.0")); err != nil {
		t.Errorf("previous build pruned: %v", err)
	}

	// A restart picks up the installed build without touching the network.
	m2 := New(Options{Root: root, Repo: "x/y", APIBase: "http://127.0.0.1:1", Enabled: func() bool { return true }})
	if rec := get(m2, http.MethodGet, "/"); rec.Body.String() != "v18" {
		t.Fatalf("after restart, / = %q", rec.Body.String())
	}
}

func TestRejectsBadDownloads(t *testing.T) {
	cases := map[string]func(gh *fakeGitHub){
		"digest mismatch": func(gh *fakeGitHub) {
			gh.publish("1.0.0", zipOf(t, map[string]string{"index.html": "x"}))
			gh.digest["1.0.0"] = "sha256:" + strings.Repeat("0", 64)
		},
		"zip slip": func(gh *fakeGitHub) {
			gh.publish("1.0.0", zipOf(t, map[string]string{"index.html": "x", "../../evil.txt": "pwn"}))
		},
		"no index.html": func(gh *fakeGitHub) {
			gh.publish("1.0.0", zipOf(t, map[string]string{"readme.txt": "x"}))
		},
		"no webui release": func(gh *fakeGitHub) {},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			gh := newFakeGitHub(t)
			setup(gh)
			m, root := newManaged(t, gh)
			st, err := m.Update(context.Background())
			if err == nil || st.Error == "" || st.Version != "" {
				t.Fatalf("got %+v, %v; want an error and nothing installed", st, err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil.txt")); err == nil {
				t.Fatal("zip slip wrote outside the folder")
			}
			if rec := get(m, http.MethodGet, "/"); !strings.Contains(rec.Body.String(), "couldn't set up") {
				t.Errorf("/ = %q", rec.Body.String())
			}
		})
	}
}

func TestWrappedZipAndSkippedReleases(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("2.0.0", zipOf(t, map[string]string{"dist/index.html": "wrapped"}))
	gh.extra = []map[string]any{
		{"tag_name": "v3.0.0-rc", "prerelease": true, "assets": []map[string]any{{"name": "moku-webui-3.0.0-rc.zip", "browser_download_url": "x"}}},
		{"tag_name": "v9", "draft": true, "assets": []map[string]any{{"name": "moku-webui-9.zip", "browser_download_url": "x"}}},
		{"tag_name": "v2.5.0", "assets": []map[string]any{{"name": "Moku-2.5.0.AppImage", "browser_download_url": "x"}}},
	}
	m, _ := newManaged(t, gh)
	if st, err := m.Update(context.Background()); err != nil || st.Version != "2.0.0" {
		t.Fatalf("got %+v, %v", st, err)
	}
	if rec := get(m, http.MethodGet, "/"); rec.Body.String() != "wrapped" {
		t.Fatalf("/ = %q", rec.Body.String())
	}
}

func TestCustomBuild(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("mine"), 0o644)
	m := New(Options{CustomDir: dir, Enabled: func() bool { return true }})
	if rec := get(m, http.MethodGet, "/x"); rec.Body.String() != "mine" {
		t.Fatalf("/x = %q", rec.Body.String())
	}
	if _, err := m.Update(context.Background()); err == nil {
		t.Fatal("update of a custom build should refuse")
	}
	if st := m.Status(); !st.Custom || st.Version != "" {
		t.Fatalf("status %+v", st)
	}

	broken := New(Options{CustomDir: t.TempDir(), Enabled: func() bool { return true }})
	if st := broken.Status(); !strings.Contains(st.Error, "no index.html") {
		t.Fatalf("missing build not reported: %+v", st)
	}
}

func TestHandler(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"index.html": "<!doctype html>app", "favicon.svg": "<svg/>", "_app/immutable/chunks/abc.js": "js",
	} {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(body), 0o644)
	}
	enabled := true
	m := New(Options{CustomDir: dir, Enabled: func() bool { return enabled }})

	cases := []struct {
		target, body, cache string
		code                int
	}{
		{"/", "app", "no-cache", 200},
		{"/favicon.svg", "<svg/>", "no-cache", 200},
		{"/_app/immutable/chunks/abc.js", "js", "public, max-age=31536000, immutable", 200},
		{"/library", "app", "no-cache", 200},
		{"/series/ext/123", "app", "no-cache", 200},
		{"/_app/immutable/chunks/gone.js", "", "", 404},
		{"/../../etc/passwd", "", "", 400},
		{"/api/nope", "", "", 404},
		{"/content/x", "", "", 404},
	}
	for _, c := range cases {
		rec := get(m, http.MethodGet, c.target)
		if rec.Code != c.code {
			t.Errorf("%s: code %d, want %d", c.target, rec.Code, c.code)
			continue
		}
		if c.code == 200 && (!strings.Contains(rec.Body.String(), c.body) || rec.Header().Get("Cache-Control") != c.cache) {
			t.Errorf("%s: body %q cache %q", c.target, rec.Body.String(), rec.Header().Get("Cache-Control"))
		}
	}
	if rec := get(m, http.MethodPost, "/library"); rec.Code != 404 {
		t.Errorf("POST /library: %d", rec.Code)
	}

	enabled = false
	if rec := get(m, http.MethodGet, "/"); !strings.Contains(rec.Body.String(), "WebUI is off") {
		t.Errorf("disabled /: %q", rec.Body.String())
	}
	if rec := get(m, http.MethodGet, "/library"); rec.Code != 404 {
		t.Errorf("disabled /library: %d", rec.Code)
	}
}

func TestVersionGate(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("0.10.3", zipOf(t, map[string]string{"index.html": "ancient"}))
	gh.publish("0.16.10", zipOf(t, map[string]string{"index.html": "v16.10"}))
	gh.publish("0.16.9", zipOf(t, map[string]string{"index.html": "v16.9"})) // listed first, lower
	root := filepath.Join(t.TempDir(), "webui")
	m := New(Options{Root: root, Repo: "r/r", APIBase: gh.srv.URL, MinVersion: "0.15.2", Enabled: func() bool { return true }})
	if st, err := m.Update(context.Background()); err != nil || st.Version != "0.16.10" {
		t.Fatalf("highest compatible should win: %+v, %v", st, err)
	}

	// Only releases below the minimum: nothing installed, and the error says why.
	old := newFakeGitHub(t)
	old.publish("0.10.3", zipOf(t, map[string]string{"index.html": "ancient"}))
	m2 := New(Options{Root: filepath.Join(t.TempDir(), "webui"), Repo: "r/r", APIBase: old.srv.URL, MinVersion: "0.15.2", Enabled: func() bool { return true }})
	if st, err := m2.Update(context.Background()); err == nil || !strings.Contains(st.Error, "0.15.2 or newer") || st.Version != "" {
		t.Fatalf("got %+v, %v", st, err)
	}

	// An installed build below the minimum isn't served after a restart.
	_ = os.MkdirAll(filepath.Join(root, "0.10.3"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "0.10.3", "index.html"), []byte("ancient"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "current"), []byte("0.10.3\n"), 0o644)
	m3 := New(Options{Root: root, Repo: "r/r", APIBase: "http://127.0.0.1:1", MinVersion: "0.15.2", Enabled: func() bool { return true }})
	if st := m3.Status(); st.Version != "" {
		t.Fatalf("served an incompatible installed build: %+v", st)
	}
}

func TestNoDowngrade(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("2.0.0", zipOf(t, map[string]string{"index.html": "v2"}))
	m, _ := newManaged(t, gh)
	if _, err := m.Update(context.Background()); err != nil {
		t.Fatal(err)
	}
	gh.order = nil // the release vanished; an older one is all that's listed
	gh.publish("1.0.0", zipOf(t, map[string]string{"index.html": "v1"}))
	if st, _ := m.Update(context.Background()); st.Version != "2.0.0" {
		t.Fatalf("downgraded: %+v", st)
	}
}

func TestVersionLess(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.15.2", "0.16.0", true}, {"0.16.9", "0.16.10", true}, {"0.16.10", "0.16.9", false},
		{"1.0", "1.0.0", false}, {"1.0.0", "1.0.1", true}, {"0.16.0", "0.16.0", false},
	} {
		if got := versionLess(c.a, c.b); got != c.want {
			t.Errorf("versionLess(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
