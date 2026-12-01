package server

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

// Prefixes that belong to the API. Paths under them never fall back to the WebUI, so a mistyped
// endpoint still answers 404 instead of an HTML page, and they stay behind auth.
var apiPrefixes = []string{"/api/", "/content/", "/proxy/", "/internal/"}

func isAPIPath(p string) bool {
	if p == "/healthz" {
		return true
	}
	for _, pre := range apiPrefixes {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// isWebUIRequest is true for requests the WebUI handler answers. They skip auth: the files are
// the same public build for everyone, and the app signs in through /api/auth like any client.
func isWebUIRequest(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && !isAPIPath(r.URL.Path)
}

// webUIHandler serves a Moku static build (adapter-static output) from dir. Files that exist are
// served as-is; other paths without an extension get index.html so client-side routes survive a
// reload. With no build in dir, / says so instead of a bare 404.
type webUIHandler struct {
	files fs.FS
	ok    bool
}

func newWebUIHandler(dir string) *webUIHandler {
	if dir == "" {
		return &webUIHandler{}
	}
	files := os.DirFS(dir)
	_, err := fs.Stat(files, "index.html")
	return &webUIHandler{files: files, ok: err == nil}
}

func (h *webUIHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isWebUIRequest(r) {
		http.NotFound(w, r)
		return
	}
	if !h.ok {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("Tsunagu is running, but no WebUI is installed.\n" +
			"Put a Moku WebUI build in webui_dir (or set TSUNAGU_WEBUI_DIR) and restart.\n"))
		return
	}

	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if info, err := fs.Stat(h.files, name); err == nil && !info.IsDir() {
		h.serve(w, r, name)
		return
	}
	if path.Ext(name) != "" {
		http.NotFound(w, r)
		return
	}
	h.serve(w, r, "index.html")
}

func (h *webUIHandler) serve(w http.ResponseWriter, r *http.Request, name string) {
	if strings.HasPrefix(name, "_app/immutable/") {
		// Content-hashed by the build, so a changed file always has a new name.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		// index.html and friends point at the current hashed files; revalidate so updates show up.
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeFileFS(w, r, h.files, name)
}
