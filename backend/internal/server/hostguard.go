package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"tsunagu/backend/internal/auth"
	"tsunagu/backend/internal/mokusync"
)

// hostGuard blocks DNS rebinding by rejecting foreign Host headers when unauthenticated.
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
