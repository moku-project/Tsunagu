package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tsunagu/backend/internal/auth"
	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

func writeBuild(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"index.html":                   "<!doctype html>app",
		"favicon.svg":                  "<svg/>",
		"_app/immutable/chunks/abc.js": "console.log(1)",
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func get(h http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestWebUIServesBuild(t *testing.T) {
	h := newWebUIHandler(writeBuild(t))

	cases := []struct {
		target, wantBody, wantCache string
		wantCode                    int
	}{
		{"/", "app", "no-cache", 200},
		{"/favicon.svg", "<svg/>", "no-cache", 200},
		{"/_app/immutable/chunks/abc.js", "console.log(1)", "public, max-age=31536000, immutable", 200},
		// Client-side routes reload into the app.
		{"/library", "app", "no-cache", 200},
		{"/series/ext/123", "app", "no-cache", 200},
		// A missing asset is a real 404, not the app shell.
		{"/_app/immutable/chunks/gone.js", "", "", 404},
		// Traversal is refused outright.
		{"/../../etc/passwd", "", "", 400},
		// API paths never fall back to the app.
		{"/api/nope", "", "", 404},
		{"/content/x", "", "", 404},
	}
	for _, c := range cases {
		rec := get(h, http.MethodGet, c.target)
		if rec.Code != c.wantCode {
			t.Errorf("%s: code %d, want %d", c.target, rec.Code, c.wantCode)
			continue
		}
		if c.wantCode != 200 {
			continue
		}
		if !strings.Contains(rec.Body.String(), c.wantBody) {
			t.Errorf("%s: body %q, want %q", c.target, rec.Body.String(), c.wantBody)
		}
		if got := rec.Header().Get("Cache-Control"); got != c.wantCache {
			t.Errorf("%s: Cache-Control %q, want %q", c.target, got, c.wantCache)
		}
	}

	if rec := get(h, http.MethodPost, "/library"); rec.Code != 404 {
		t.Errorf("POST /library: code %d, want 404", rec.Code)
	}
}

func TestWebUIWithoutBuild(t *testing.T) {
	for _, dir := range []string{"", t.TempDir()} {
		h := newWebUIHandler(dir)
		if rec := get(h, http.MethodGet, "/"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "no WebUI is installed") {
			t.Errorf("dir %q: / = %d %q", dir, rec.Code, rec.Body.String())
		}
		if rec := get(h, http.MethodGet, "/library"); rec.Code != 404 {
			t.Errorf("dir %q: /library = %d, want 404", dir, rec.Code)
		}
	}
}

func TestWebUISkipsAuthButAPIDoesNot(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	conn, err := tdb.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	h := authMiddleware("secret", auth.New(sqlcgen.New(conn)), ok)

	for target, want := range map[string]int{
		"/":                        200,
		"/library":                 200,
		"/_app/immutable/x.js":     200,
		"/api/graphql":             401,
		"/api/graphql/playground":  401,
		"/content/1/2":             401,
		"/proxy/cover/1":           401,
		"/api/backups/import-file": 401,
	} {
		if rec := get(h, http.MethodGet, target); rec.Code != want {
			t.Errorf("GET %s: %d, want %d", target, rec.Code, want)
		}
	}
	if rec := get(h, http.MethodPost, "/library"); rec.Code != 401 {
		t.Errorf("POST /library: %d, want 401", rec.Code)
	}
}
