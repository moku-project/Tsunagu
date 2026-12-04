package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"tsunagu/backend/internal/auth"
	"tsunagu/backend/internal/mokusync"
)

// hostGuard blocks DNS rebinding while the server has no token or password.
//
// A web page on attacker.example can make its own name resolve to 127.0.0.1
// (or a LAN address) and then call this server from the browser as a
// same-origin request: its Origin equals its Host, which the origin check
// accepts. What gives it away is the Host header, which still names the
// attacker's domain. So with nothing else protecting the API, a request is
// served only when its Host is:
//   - an IP address (rebinding needs a domain name the attacker controls),
//   - localhost or *.localhost (including tauri.localhost),
//   - a single-label or .local name, which public DNS can't serve,
//   - the configured public_url's host, or an allowed_origins host.
//
// Paired devices authenticate with their own tokens and are not checked.
func hostGuard(token, publicURL, allowedOrigins string, am *auth.Manager, next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, u := range append([]string{publicURL}, splitOrigins(allowedOrigins)...) {
		if p, err := url.Parse(strings.TrimSpace(u)); err == nil && p.Hostname() != "" {
			allowed[strings.ToLower(p.Hostname())] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token == "" && !strings.HasPrefix(r.URL.Path, mokusync.PeerPrefix) &&
			!hostAllowed(r.Host, allowed) && !am.PasswordSet(r.Context()) {
			http.Error(w, "unrecognized host; set a password to reach this server by name", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hostAllowed(hostport string, allowed map[string]bool) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	switch {
	case host == "":
		return true // HTTP/1.0 without Host: not a browser
	case net.ParseIP(host) != nil:
		return true
	case host == "localhost" || strings.HasSuffix(host, ".localhost"):
		return true
	case !strings.Contains(host, "."), strings.HasSuffix(host, ".local"):
		return true
	}
	return allowed[host]
}
