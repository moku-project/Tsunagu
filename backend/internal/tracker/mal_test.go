package tracker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"tsunagu/backend/internal/contenttype"
)

func TestMALAuthURLAndPKCE(t *testing.T) {
	m := NewMAL(MALConfig{ClientID: "cid", ClientSecret: "sec"})
	if !m.Configured() {
		t.Fatal("should be configured")
	}
	raw := m.AuthURL()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "plain" {
		t.Errorf("method = %q", q.Get("code_challenge_method"))
	}
	state, chal := q.Get("state"), q.Get("code_challenge")
	if state == "" || chal == "" {
		t.Fatal("missing state/challenge")
	}
	m.mu.Lock()
	e, ok := m.pkce[state]
	m.mu.Unlock()
	if !ok || e.verifier != chal {
		t.Fatal("verifier not stored / != challenge (plain)")
	}

	if _, err := m.CompleteAuth(t.Context(), url.Values{"code": {"x"}, "state": {"nope"}}); err == nil {
		t.Error("unknown state should fail")
	}
}

func TestMALUnconfigured(t *testing.T) {
	m := NewMAL(MALConfig{})
	if m.Configured() || m.AuthURL() != "" {
		t.Fatal("blank config must be unconfigured with no auth URL")
	}
}

func TestMALIDAndStatus(t *testing.T) {
	if k, id := malSplitID("anime:678"); k != "anime" || id != "678" {
		t.Errorf("split = %q %q", k, id)
	}
	if k, id := malSplitID("12345"); k != "manga" || id != "12345" {
		t.Errorf("bare split = %q %q", k, id)
	}
	if n, ok := MALID("anime:678"); !ok || n != 678 {
		t.Errorf("MALID = %d %v", n, ok)
	}
	if _, ok := MALID("manga:"); ok {
		t.Error("an empty id has no MAL id")
	}
	if u := MALURL(contenttype.Novel, "12"); u != "https://myanimelist.net/manga/12" {
		t.Errorf("novel url = %q", u)
	}
	if canonicalToMALStatus(StatusReading, "anime") != "watching" {
		t.Error("anime reading -> watching")
	}
	if canonicalToMALStatus(StatusReading, "manga") != "reading" {
		t.Error("manga reading -> reading")
	}
	if malStatusToCanonical("watching", true) != StatusRereading {
		t.Error("rereading flag")
	}
	if malStatusToCanonical("plan_to_watch", false) != StatusPlanToRead {
		t.Error("plan_to_watch -> PlanToRead")
	}
}

func TestMALExchangeNeedsCode(t *testing.T) {
	m := NewMAL(MALConfig{ClientID: "c", ClientSecret: "s"})
	if _, err := m.Exchange(t.Context(), "https://x/cb?state=abc"); err == nil || !strings.Contains(err.Error(), "code") {
		t.Errorf("want code error, got %v", err)
	}
}

func TestLoopbackAsLocalhost(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:6007/api/tracker/mal/callback":       "http://localhost:6007/api/tracker/mal/callback",
		"http://[::1]:6007/api/tracker/mal/callback":           "http://localhost:6007/api/tracker/mal/callback",
		"http://localhost:6007/api/tracker/mal/callback":       "http://localhost:6007/api/tracker/mal/callback",
		"https://tsunagu.example.com/api/tracker/mal/callback": "https://tsunagu.example.com/api/tracker/mal/callback",
		"http://192.168.0.10:6007/api/tracker/mal/callback":    "http://192.168.0.10:6007/api/tracker/mal/callback",
	}
	for in, want := range cases {
		if got := loopbackAsLocalhost(in); got != want {
			t.Errorf("loopbackAsLocalhost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMALRereadFlags(t *testing.T) {
	cases := []struct {
		kind, field, other string
	}{{"manga", "is_rereading", "is_rewatching"}, {"anime", "is_rewatching", "is_rereading"}}
	for _, c := range cases {
		f := malPushForm(c.kind, Track{Status: StatusRereading, LastChapterRead: 3})
		if f.Get(c.field) != "true" || f.Has(c.other) {
			t.Errorf("%s rereading push = %v", c.kind, f)
		}
		if s := f.Get("status"); s != canonicalToMALStatus(StatusReading, c.kind) {
			t.Errorf("%s rereading status = %q", c.kind, s)
		}
		// Leaving a reread has to clear the flag, or MAL keeps reporting it.
		if f := malPushForm(c.kind, Track{Status: StatusCompleted}); f.Get(c.field) != "false" {
			t.Errorf("%s completed push = %v", c.kind, f)
		}
		if !strings.Contains(malNodeFields(c.kind), c.field) || strings.Contains(malNodeFields(c.kind), c.other) {
			t.Errorf("%s fields = %s", c.kind, malNodeFields(c.kind))
		}
	}

	if malStatusToCanonical("completed", true) != StatusRereading || malStatusToCanonical("on_hold", true) != StatusOnHold {
		t.Error("the reread flag should count on completed but not on hold")
	}

	var n malNode
	_ = json.Unmarshal([]byte(`{"id":1,"title":"x","my_list_status":{"status":"watching","is_rewatching":true,"num_episodes_watched":4}}`), &n)
	if tr := (&MAL{}).trackFromNode("anime", "1", n); tr.Status != StatusRereading || tr.LastChapterRead != 4 {
		t.Errorf("anime rewatch track = %+v", tr)
	}
}

func TestMALListLibrary(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
		q := r.URL.Query()
		isList := strings.HasPrefix(r.URL.Path, "/users/@me/")
		if r.Header.Get("Authorization") != "Bearer tok" || isList && (q.Get("nsfw") != "true" || q.Get("limit") != "1000") {
			http.Error(w, "bad request "+r.URL.String(), http.StatusBadRequest)
			return
		}
		entry := func(id int, title, en, media, status string, read float64, reread bool) map[string]any {
			return map[string]any{
				"node": map[string]any{
					"id": id, "title": title, "media_type": media, "num_chapters": 50, "num_episodes": 12,
					"alternative_titles": map[string]any{"en": en, "ja": " 進撃の巨人 ", "synonyms": []string{"AoT", " ", "aot", en}},
					"main_picture":       map[string]any{"medium": "m.jpg", "large": "l.jpg"},
				},
				"list_status": map[string]any{
					"status": status, "score": 7, "num_chapters_read": read, "num_episodes_watched": read,
					"is_rereading":  reread && strings.Contains(r.URL.Path, "manga"),
					"is_rewatching": reread && strings.Contains(r.URL.Path, "anime"),
				},
			}
		}
		var resp map[string]any
		switch {
		case r.URL.Path == "/users/@me/mangalist" && q.Get("offset") == "0":
			resp = map[string]any{
				"data": []any{
					entry(1, "Shingeki no Kyojin", "Attack on Titan", "manga", "reading", 30, false),
					entry(2, "Overlord", "Overlord", "light_novel", "reading", 4, false),
				},
				"paging": map[string]any{"next": "https://api.myanimelist.net/v2/users/@me/mangalist?offset=1000"},
			}
		case r.URL.Path == "/users/@me/mangalist" && q.Get("offset") == "1000":
			resp = map[string]any{"data": []any{
				entry(3, "Berserk", " ", "manga", "reading", 10, true),
				entry(4, "Vagabond", "", "manga", "completed", 327, false),
			}}
		case r.URL.Path == "/users/@me/animelist":
			resp = map[string]any{"data": []any{entry(9, "Sousou no Frieren", "Frieren", "tv", "watching", 3, true)}}
		case r.URL.Path == "/manga/1":
			resp = map[string]any{"id": 1, "title": "Shingeki no Kyojin", "my_list_status": map[string]any{"status": "completed", "num_chapters_read": 139}}
		default:
			http.Error(w, "unexpected "+r.URL.String(), http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	orig := malAPI
	malAPI = srv.URL
	defer func() { malAPI = orig }()

	m := NewMAL(MALConfig{ClientID: "cid"})
	a := Auth{AccessToken: "tok"}

	all, err := m.ListLibrary(t.Context(), a, "manga", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 {
		t.Fatalf("want two pages, got requests %v", paths)
	}
	ids := make([]string, 0, len(all))
	for _, e := range all {
		ids = append(ids, e.RemoteID)
	}
	if strings.Join(ids, ",") != "manga:1,manga:3,manga:4" {
		t.Fatalf("manga list should skip novels: %v", ids)
	}
	if e := all[0]; e.Title != "Shingeki no Kyojin" || e.TitleRomaji != "Shingeki no Kyojin" || e.TitleEnglish != "Attack on Titan" ||
		e.Status != StatusReading || e.RemoteStatus != "reading" || e.Progress != 30 || e.Score != 7 ||
		e.CoverURL != "l.jpg" || e.MediaType != "MANGA" || e.URL != "https://myanimelist.net/manga/1" || e.TotalChapters != 50 {
		t.Errorf("entry 0: %+v", e)
	}
	if e := all[0]; e.TitleNative != "進撃の巨人" || strings.Join(e.Synonyms, "|") != "AoT" {
		t.Errorf("entry 0 should carry the Japanese title and synonyms without blanks or repeats: %q %q", e.TitleNative, e.Synonyms)
	}
	if all[1].Status != StatusRereading || all[1].TitleEnglish != "" {
		t.Errorf("is_rereading should mean Rereading and a blank English title should stay blank: %+v", all[1])
	}

	reading, err := m.ListLibrary(t.Context(), a, "manga", []Status{StatusReading, StatusCompleted})
	if err != nil || len(reading) != 2 || reading[0].RemoteID != "manga:1" || reading[1].RemoteID != "manga:4" {
		t.Errorf("status filter: %+v, %v", reading, err)
	}

	novels, err := m.ListLibrary(t.Context(), a, "novel", nil)
	if err != nil || len(novels) != 1 || novels[0].RemoteID != "manga:2" {
		t.Errorf("novel list: %+v, %v", novels, err)
	}

	anime, err := m.ListLibrary(t.Context(), a, "anime", nil)
	if err != nil || len(anime) != 1 {
		t.Fatalf("anime list: %+v, %v", anime, err)
	}
	if e := anime[0]; e.RemoteID != "anime:9" || e.Status != StatusRereading || e.MediaType != "ANIME" || e.TotalChapters != 12 || e.Progress != 3 {
		t.Errorf("anime entry (is_rewatching should mean Rereading): %+v", e)
	}

	before := len(paths)
	tr, err := m.Bind(t.Context(), a, "manga:1")
	if err != nil || len(paths) != before || tr.LastChapterRead != 30 || tr.Status != StatusReading {
		t.Errorf("Bind right after a list should come from the list: %+v, %v, %d new requests", tr, err, len(paths)-before)
	}
	tr, err = m.Refresh(t.Context(), a, tr)
	if err != nil || len(paths) != before+1 || tr.LastChapterRead != 139 || tr.Status != StatusCompleted {
		t.Errorf("Refresh should always ask MAL: %+v, %v", tr, err)
	}
}
