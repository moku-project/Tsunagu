package sync

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
)

func TestEveryLanguageOfAnExtensionBecomesASourceOfItsOwn(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`INSERT INTO repositories (id, index_url) VALUES (1, 'https://a/index.min.json');
		INSERT INTO extensions (id, repository_id, package_name, name, version, content_type, lang, apk_url, installed, installed_version)
		VALUES (1, 1, 'multi.src', 'Multi', '2', 'manga', 'all', 'x.apk', 1, '2')`); err != nil {
		t.Fatal(err)
	}
	s := New(conn, sqlcgen.New(conn), dir, dir)
	ctx := context.Background()
	base, err := s.q.GetExtension(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	lang := func(id, lang string, source int64) *sandboxv1.Extension {
		return &sandboxv1.Extension{Id: id, Lang: lang, SourceId: source, ContentType: sandboxv1.ContentType_MANGA}
	}
	packages := func(exts []sqlcgen.Extension, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range exts {
			out = append(out, e.PackageName)
		}
		return out
	}

	s.RecordLoaded(ctx, base, []*sandboxv1.Extension{lang("multi.src", "en", 10), lang("multi.src#20", "ja", 20), lang("multi.src#30", "fr", 30)})
	if got, want := packages(s.ExtensionSources(ctx, "multi.src")), []string{"multi.src", "multi.src#30", "multi.src#20"}; !slices.Equal(got, want) {
		t.Fatalf("sources %v, want %v", got, want)
	}
	if got := packages(s.ListInstalledExtensions(ctx)); !slices.Equal(got, []string{"multi.src"}) {
		t.Errorf("browsable before switching any language on: %v, want only the extension's own", got)
	}
	if _, err := s.SetExtensionEnabled(ctx, "multi.src#20", true); err != nil {
		t.Fatal(err)
	}
	if got := packages(s.ListInstalledExtensions(ctx)); len(got) != 2 {
		t.Errorf("browsable after switching Japanese on: %v", got)
	}
	exts, _, err := s.QueryExtensions(ctx, ExtensionQuery{Limit: 10})
	if got := packages(exts, err); !slices.Equal(got, []string{"multi.src"}) {
		t.Errorf("extension list %v, want languages left out", got)
	}
	if ja, err := s.q.GetExtensionByPackageName(ctx, "multi.src#20"); err != nil || ja.SourceID != 20 || ja.Lang != "ja" || ja.InstalledVersion.String != "2" {
		t.Errorf("Japanese source %+v %v", ja, err)
	}

	s.RecordLoaded(ctx, base, []*sandboxv1.Extension{lang("multi.src", "en", 10), lang("multi.src#20", "ja", 20)})
	if fr, _ := s.q.GetExtensionByPackageName(ctx, "multi.src#30"); fr.Installed {
		t.Error("a language the update dropped is still installed")
	}
	if ja, _ := s.q.GetExtensionByPackageName(ctx, "multi.src#20"); !ja.Enabled {
		t.Error("reloading switched a chosen language off again")
	}

	if _, err := s.UninstallExtension(ctx, "multi.src"); err != nil {
		t.Fatal(err)
	}
	if ja, _ := s.q.GetExtensionByPackageName(ctx, "multi.src#20"); ja.Installed {
		t.Error("a language outlived its extension's uninstall")
	}
}
