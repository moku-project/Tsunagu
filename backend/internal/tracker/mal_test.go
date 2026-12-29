package tracker

import (
	"encoding/json"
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
