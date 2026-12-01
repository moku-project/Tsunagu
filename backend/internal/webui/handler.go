package webui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Prefixes that belong to the API. Paths under them never fall back to the WebUI, so a mistyped
// endpoint still answers 404 instead of an HTML page, and they stay behind auth.
var apiPrefixes = []string{"/api/", "/content/", "/proxy/", "/internal/"}

func IsAPIPath(p string) bool {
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

// IsPageRequest is true for requests the WebUI answers. They skip auth: the files are the same
// public build for everyone, and the app signs in through /api/auth like any client.
func IsPageRequest(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && !IsAPIPath(r.URL.Path)
}

// ServeHTTP serves the current build. Files that exist are served as-is; other paths without an
// extension get index.html so client-side routes survive a reload.
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !IsPageRequest(r) {
		http.NotFound(w, r)
		return
	}
	s := m.served.Load()
	if !m.opt.Enabled() || s == nil {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write([]byte(m.unavailableMessage()))
		return
	}

	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if info, err := fs.Stat(s.files, name); err == nil && !info.IsDir() {
		serveFile(w, r, s.files, name)
		return
	}
	if path.Ext(name) != "" {
		http.NotFound(w, r)
		return
	}
	serveFile(w, r, s.files, "index.html")
}

func (m *Manager) unavailableMessage() string {
	st := m.Status()
	switch {
	case !st.Enabled:
		return "Tsunagu is running. The WebUI is off: set webui_enabled = true in tsunagu.toml or turn it on from a connected app.\n"
	case st.Updating:
		return "Tsunagu is downloading the WebUI. Reload in a moment.\n"
	case st.Error != "":
		return "Tsunagu couldn't set up the WebUI: " + st.Error + "\n"
	default:
		return "Tsunagu is setting up the WebUI. Reload in a moment.\n"
	}
}

func serveFile(w http.ResponseWriter, r *http.Request, files fs.FS, name string) {
	if strings.HasPrefix(name, "_app/immutable/") {
		// Content-hashed by the build, so a changed file always has a new name.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		// index.html and friends point at the current hashed files; revalidate so updates show up.
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeFileFS(w, r, files, name)
}
