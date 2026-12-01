package server

import (
	"net/http"
	"net/http/httptest"

	"path/filepath"

	"testing"

	"tsunagu/backend/internal/auth"
	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

func get(h http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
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
