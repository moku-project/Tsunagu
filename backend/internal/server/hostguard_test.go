package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/auth"
	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/mokusync"
)

func newAuth(t *testing.T) *auth.Manager {
	t.Helper()
	conn, err := tdb.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return auth.New(sqlcgen.New(conn))
}

func requestHost(h http.Handler, host, path string) int {
	req := httptest.NewRequest(http.MethodPost, "http://x"+path, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// A page on a rebinding domain sends Origin == Host, which the origin check
// accepted, so with no password it could drive the whole API.
func TestHostGuardBlocksRebinding(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	am := newAuth(t)
	h := hostGuard("", "https://tsunagu.home.example:6007", "https://moku.example.com, http://reader.example.org", am, ok)

	cases := map[string]int{
		"attacker.example:6007":      http.StatusForbidden,
		"localhost.attacker.example": http.StatusForbidden,
		"127.0.0.1:6007":             http.StatusOK,
		"[::1]:6007":                 http.StatusOK,
		"192.168.1.5:6007":           http.StatusOK, // LAN by address
		"localhost:6007":             http.StatusOK, // WebUI, Moku dev server
		"tauri.localhost":            http.StatusOK, // Moku desktop
		"mypc.local:6007":            http.StatusOK,
		"nas:6007":                   http.StatusOK,
		"tsunagu.home.example:6007":  http.StatusOK, // public_url
		"moku.example.com":           http.StatusOK, // allowed_origins
		"READER.example.org.":        http.StatusOK,
		"":                           http.StatusOK,
	}
	for host, want := range cases {
		if got := requestHost(h, host, "/api/graphql"); got != want {
			t.Errorf("Host %q: status %d, want %d", host, got, want)
		}
	}
	if got := requestHost(h, "attacker.example", mokusync.PeerPrefix+"hello"); got != http.StatusOK {
		t.Errorf("peer request blocked: %d", got)
	}
}

// With a password or token the API is protected anyway, and a server reached
// by any name (a reverse proxy, a LAN DNS name) keeps working.
func TestHostGuardAllowsAnyHostWithAuth(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	if got := requestHost(hostGuard("secret", "", "", newAuth(t), ok), "media.example.com", "/api/graphql"); got != http.StatusOK {
		t.Errorf("with a token: %d", got)
	}
	am := newAuth(t)
	if err := am.SetPassword(context.Background(), "pw"); err != nil {
		t.Fatal(err)
	}
	if got := requestHost(hostGuard("", "", "", am, ok), "media.example.com", "/api/graphql"); got != http.StatusOK {
		t.Errorf("with a password: %d", got)
	}
}
