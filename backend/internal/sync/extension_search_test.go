package sync

import (
	"context"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/repository"
)

func TestExtensionSearchIgnoresSpaces(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`INSERT INTO repositories (id, index_url) VALUES (1, 'https://a/index.min.json')`); err != nil {
		t.Fatal(err)
	}
	s := New(conn, sqlcgen.New(conn), dir, dir)
	ctx := context.Background()
	if err := s.applyRepoIndex(ctx, 1, []repository.ParsedExtension{
		{PackageName: "lnreader.plugin.narc", Name: "Novel Archive", VersionName: "1", Lang: "en", ApkURL: "https://a/1"},
		{PackageName: "lnreader.plugin.other", Name: "Other Site", VersionName: "1", Lang: "en", ApkURL: "https://a/2"},
	}); err != nil {
		t.Fatal(err)
	}

	for _, search := range []string{"novelarchive", "NovelArch", "novel archive", "novel a", "Archive"} {
		got, total, err := s.QueryExtensions(ctx, ExtensionQuery{Search: search})
		if err != nil {
			t.Fatal(err)
		}
		if total != 1 || len(got) != 1 || got[0].Name != "Novel Archive" {
			t.Errorf("search %q: got %d (total %d), want just Novel Archive", search, len(got), total)
		}
		langs, err := s.ExtensionLanguages(ctx, ExtensionQuery{Search: search})
		if err != nil || len(langs) != 1 {
			t.Errorf("search %q: languages %v %v", search, langs, err)
		}
	}
	if got, _, _ := s.QueryExtensions(ctx, ExtensionQuery{Search: "zzz"}); len(got) != 0 {
		t.Errorf("unrelated search matched %d", len(got))
	}
}
