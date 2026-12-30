package sync

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/repository"
)

func TestMirroredPackageKeepsItsRepo(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`INSERT INTO repositories (id, index_url) VALUES (1, 'https://a/index.min.json'), (2, 'https://b/index.min.json')`); err != nil {
		t.Fatal(err)
	}
	q := sqlcgen.New(conn)
	s := New(conn, q, dir, dir)
	ctx := context.Background()
	pkg := "eu.kanade.tachiyomi.extension.en.x"
	index := func(apk string) []repository.ParsedExtension {
		return []repository.ParsedExtension{{PackageName: pkg, Name: "X", VersionName: "1", Lang: "en", ApkURL: apk}}
	}

	if err := s.applyRepoIndex(ctx, 1, index("https://a/x.apk")); err != nil {
		t.Fatal(err)
	}
	if err := s.applyRepoIndex(ctx, 2, index("https://b/x.apk")); err != nil {
		t.Fatal(err)
	}
	ext, err := q.GetExtensionByPackageName(ctx, pkg)
	if err != nil || ext.RepositoryID != 1 || ext.ApkUrl != "https://a/x.apk" {
		t.Fatalf("mirror overwrote the owning repo's row: %+v %v", ext, err)
	}

	if _, err := conn.Exec(`UPDATE extensions SET installed = TRUE, installed_version = '1'`); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRepository(ctx, 1); err != nil {
		t.Fatal(err)
	}
	ext, err = q.GetExtensionByPackageName(ctx, pkg)
	if err != nil || !ext.Installed {
		t.Fatalf("installed extension lost with its repo: %+v %v", ext, err)
	}
	// The mirror can now provide updates for it.
	if err := s.applyRepoIndex(ctx, 2, index("https://b/x.apk")); err != nil {
		t.Fatal(err)
	}
	if ext, _ = q.GetExtensionByPackageName(ctx, pkg); ext.RepositoryID != 2 || !ext.Installed {
		t.Fatalf("mirror did not take over: %+v", ext)
	}
}

func TestAddingARepoAgainKeepsOneRow(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	index := `{"name":"Repo","extensionList":{"extensions":[{"name":"X","packageName":"eu.kanade.tachiyomi.extension.en.x","resources":{"apkUrl":"https://e/x.apk"},"versionCode":"1","versionName":"1.6.1","sources":[{"id":"1","name":"X","language":"en"}]}]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(index)) }))
	defer srv.Close()
	s := New(conn, sqlcgen.New(conn), dir, dir)
	ctx := context.Background()

	first, err := s.AddRepository(ctx, srv.URL+"/repo/index.pb", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.AddRepository(ctx, srv.URL+"/repo/index.json", "")
	if err != nil {
		t.Fatal(err)
	}
	repos, _ := s.ListRepositories(ctx)
	if len(repos) != 1 || second.ID != first.ID || second.IndexUrl != srv.URL+"/repo/index.json" {
		t.Fatalf("want one repo under the newest link, got %+v", repos)
	}
}

func TestSyncStaleRepositoriesSkipsFreshOnes(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		w.Write([]byte(`{"name":"Repo","extensionList":{"extensions":[]}}`))
	}))
	defer srv.Close()
	if _, err := conn.Exec(`INSERT INTO repositories (id, index_url, last_synced_at) VALUES (1, ?, CURRENT_TIMESTAMP), (2, ?, datetime('now', '-2 days')), (3, ?, NULL)`,
		srv.URL+"/fresh/index.json", srv.URL+"/old/index.json", srv.URL+"/never/index.json"); err != nil {
		t.Fatal(err)
	}
	New(conn, sqlcgen.New(conn), dir, dir).SyncStaleRepositories(context.Background(), 12*time.Hour)
	if hits["/fresh/index.json"] != 0 || hits["/old/index.json"] != 1 || hits["/never/index.json"] != 1 {
		t.Fatalf("hits %v", hits)
	}
}
