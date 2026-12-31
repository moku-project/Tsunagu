package repository

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func bytesField(b []byte, num protowire.Number, v []byte) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, v)
}

func novelIndexPB() []byte {
	var res []byte
	res = bytesField(res, 501, []byte("https://example.com/novel.jar"))
	var src []byte
	src = bytesField(src, 3, []byte("en"))
	var ext []byte
	ext = bytesField(ext, 1, []byte("Example Novel"))
	ext = bytesField(ext, 2, []byte("eu.kanade.tachiyomi.novelextension.en.example"))
	ext = bytesField(ext, 3, res)
	ext = bytesField(ext, 6, []byte("1.6.12"))
	ext = bytesField(ext, 8, src)
	list := bytesField(nil, 1, ext)
	idx := bytesField(nil, 1, []byte("Example Novels"))
	return bytesField(idx, 101, list)
}

const decoyIndex = `[{"name":"Outdated App","pkg":"eu.kanade.tachiyomi.extension.all.outdated","apk":"x.apk","lang":"all","version":"1.4.1"}]`

func TestFetchIndexFollowsIndexV2(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/repo/index.min.json", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(decoyIndex)) })
	mux.HandleFunc("/repo/repo.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"index_v2":"` + srv.URL + `/repo/index.pb","meta":{"name":"Example Novels"}}`))
	})
	mux.HandleFunc("/repo/index.pb", func(w http.ResponseWriter, _ *http.Request) { w.Write(novelIndexPB()) })
	mux.HandleFunc("/plain/index.min.json", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(decoyIndex)) })

	for _, u := range []string{srv.URL + "/repo/index.min.json", srv.URL + "/repo/repo.json"} {
		exts, err := FetchIndex(u)
		if err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		if len(exts) != 1 || exts[0].Name != "Example Novel" || exts[0].JarURL != "https://example.com/novel.jar" || exts[0].Lang != "en" {
			t.Fatalf("%s: got %+v, want the Example Novel entry from index_v2", u, exts)
		}
	}

	// No repo.json: the index is used as given.
	exts, err := FetchIndex(srv.URL + "/plain/index.min.json")
	if err != nil || len(exts) != 1 || exts[0].Name != "Outdated App" {
		t.Fatalf("plain index: %+v %v", exts, err)
	}
}

func TestClassifyContentType(t *testing.T) {
	for pkg, want := range map[string]string{
		"eu.kanade.tachiyomi.extension.en.example":      "manga",
		"eu.kanade.tachiyomi.animeextension.en.example": "anime",
		"eu.kanade.tachiyomi.novelextension.en.example": "novel",
	} {
		if got := ClassifyContentType(pkg); got != want {
			t.Errorf("ClassifyContentType(%q) = %q, want %q", pkg, got, want)
		}
	}
}

// aniyomiIndexPB is shaped like Secozzi's: field 8 is a flag and sources sit in field 9.
func aniyomiIndexPB() []byte {
	res := bytesField(nil, 1, []byte("https://example.com/anime.apk"))
	src := bytesField(nil, 3, []byte("all"))
	var ext []byte
	ext = bytesField(ext, 1, []byte("Example Anime"))
	ext = bytesField(ext, 2, []byte("eu.kanade.tachiyomi.animeextension.all.example"))
	ext = bytesField(ext, 3, res)
	ext = bytesField(ext, 6, []byte("17.2"))
	ext = protowire.AppendTag(ext, 8, protowire.VarintType)
	ext = protowire.AppendVarint(ext, 1)
	ext = bytesField(ext, 9, src)
	idx := bytesField(nil, 1, []byte("Example Anime Repo"))
	return bytesField(idx, 101, bytesField(nil, 1, ext))
}

func TestFetchIndexAniyomiLayout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(aniyomiIndexPB()) }))
	defer srv.Close()
	exts, err := FetchIndex(srv.URL + "/index.pb")
	if err != nil {
		t.Fatal(err)
	}
	if len(exts) != 1 || exts[0].PackageName != "eu.kanade.tachiyomi.animeextension.all.example" || exts[0].Lang != "all" {
		t.Fatalf("got %+v", exts)
	}
}

func TestFetchIndexFallsBackWhenIndexV2IsDead(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/repo/repo.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"index_v2":"` + srv.URL + `/moved/index.pb"}`))
	})
	mux.HandleFunc("/repo/index.min.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"name":"Tachiyomi: Example","pkg":"eu.kanade.tachiyomi.extension.all.example","apk":"x.apk","lang":"all","version":"1.4.1"}]`))
	})
	exts, err := FetchIndex(srv.URL + "/repo/index.min.json")
	if err != nil || len(exts) != 1 || exts[0].PackageName != "eu.kanade.tachiyomi.extension.all.example" {
		t.Fatalf("got %+v %v", exts, err)
	}
}

const jsonIndex = `{"name":"Keiyoushi","signingKey":"9add","extensionList":{"extensions":[
{"name":"MangaDex","packageName":"eu.kanade.tachiyomi.extension.all.mangadex","resources":{"apkUrl":"https://example.com/mangadex.apk","jarUrl":"https://example.com/mangadex.jar"},
 "versionCode":"106009","versionName":"1.6.9","contentWarning":"CONTENT_WARNING_MIXED","sources":[{"id":"2499283573021220255","name":"MangaDex","language":"en"},{"id":"1","name":"MangaDex","language":"ja"}]},
{"name":"Adult","packageName":"eu.kanade.tachiyomi.extension.en.adult","resources":{"apkUrl":"https://example.com/adult.apk"},
 "versionCode":"1","versionName":"1.6.1","contentWarning":"CONTENT_WARNING_NSFW","sources":[{"id":"2","name":"Adult","language":"en"}]}]}}`

func TestFetchIndexJSONObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(jsonIndex)) }))
	defer srv.Close()
	exts, err := FetchIndex(srv.URL + "/repo/index.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(exts) != 2 || exts[0].PackageName != "eu.kanade.tachiyomi.extension.all.mangadex" || exts[0].JarURL != "https://example.com/mangadex.jar" {
		t.Fatalf("got %+v", exts)
	}
	if exts[0].IsNsfw || !exts[1].IsNsfw {
		t.Fatalf("mixed must not be adult, NSFW must be: %+v", exts)
	}
}

func TestRepoFolder(t *testing.T) {
	base := "https://raw.githubusercontent.com/keiyoushi/extensions/repo"
	for _, u := range []string{base, base + "/", base + "/index.json", base + "/index.pb", base + "/index.min.json", base + "/repo.json"} {
		if got := RepoFolder(u); got != base {
			t.Errorf("RepoFolder(%q) = %q", u, got)
		}
	}
}

// A repo's version string must not steer the download outside the cache.
func TestDownloadExtensionFileStaysInCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("jar"))
	}))
	defer srv.Close()
	cache := filepath.Join(t.TempDir(), "cache")
	path, err := DownloadExtensionFile(cache, "eu.kanade.tachiyomi.extension.en.x", "1/../../../escaped", srv.URL, "jar")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != cache {
		t.Fatalf("downloaded to %s, outside %s", path, cache)
	}
}

// Backups name sources by ID, so every index format keeps them.
func TestFetchIndexKeepsSourceIDs(t *testing.T) {
	legacy := `[{"name":"Tachiyomi: Example","pkg":"eu.kanade.tachiyomi.extension.all.example","apk":"x.apk","lang":"all","version":"1.4.1",
		"sources":[{"name":"Example","lang":"en","id":"2499283573021220255"},{"name":"Example","lang":"ja","id":7}]}]`
	index := `{"name":"Repo","extensionList":{"extensions":[{"name":"Example","packageName":"eu.kanade.tachiyomi.extension.en.example",
		"resources":{"apkUrl":"https://example.com/x.apk"},"versionName":"1.4.1","sources":[{"id":"42","name":"Example","language":"en"}]}]}}`
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/legacy/index.min.json", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(legacy)) })
	mux.HandleFunc("/new/index.json", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(index)) })

	exts, err := FetchIndex(srv.URL + "/legacy/index.min.json")
	if err != nil || len(exts) != 1 {
		t.Fatalf("legacy: %+v %v", exts, err)
	}
	if got := exts[0].Sources; len(got) != 2 || got[0].ID != 2499283573021220255 || got[1].ID != 7 || got[1].Lang != "ja" {
		t.Fatalf("legacy sources: %+v", got)
	}
	exts, err = FetchIndex(srv.URL + "/new/index.json")
	if err != nil || len(exts) != 1 {
		t.Fatalf("index.json: %+v %v", exts, err)
	}
	if got := exts[0].Sources; len(got) != 1 || got[0].ID != 42 || got[0].Lang != "en" {
		t.Fatalf("index.json sources: %+v", got)
	}
}
