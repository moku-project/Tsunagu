package mangabaka

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/metadata"
)

// fakeDump writes a dump with the tables and columns the import reads.
func fakeDump(t *testing.T, rows string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "series.sqlite")
	conn, err := db.OpenRaw(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT);
		CREATE TABLE series (id INTEGER PRIMARY KEY, authors TEXT, artists TEXT, cover_url_template TEXT, published_start_date TEXT, status TEXT NOT NULL,
			content_rating TEXT NOT NULL, type TEXT NOT NULL);
		CREATE TABLE series_titles (series_id INTEGER NOT NULL, position INTEGER NOT NULL, language TEXT NOT NULL,
			traits TEXT NOT NULL, title TEXT NOT NULL, is_primary INTEGER NOT NULL, PRIMARY KEY (series_id, position));
		CREATE TABLE series_sources (series_id INTEGER NOT NULL, provider TEXT NOT NULL, id TEXT, PRIMARY KEY (series_id, provider));
		CREATE TABLE series_merged (id INTEGER PRIMARY KEY, merged_with INTEGER NOT NULL);
		CREATE TABLE tags (id INTEGER PRIMARY KEY, merged_with INTEGER, is_genre INTEGER NOT NULL, name TEXT NOT NULL);
		CREATE TABLE series_tags (series_id INTEGER NOT NULL, position INTEGER NOT NULL, tag_id INTEGER NOT NULL,
			is_spoiler INTEGER, weight TEXT NOT NULL, PRIMARY KEY (series_id, tag_id));
		INSERT INTO meta VALUES ('schema_version', '2.0');
		INSERT INTO tags (id, merged_with, is_genre, name) VALUES
			(1, NULL, 1, 'Action'), (2, NULL, 1, 'Science Fiction'), (3, NULL, 0, 'Time Travel'), (4, 3, 0, 'Time Loop');
	` + rows); err != nil {
		t.Fatal(err)
	}
	return path
}

func ourDB(t *testing.T, rows string) *sql.DB {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(rows); err != nil {
		t.Fatal(err)
	}
	return conn
}

func linkOf(t *testing.T, conn *sql.DB, mediaID int64) string {
	t.Helper()
	var id string
	err := conn.QueryRow(`SELECT provider_id FROM metadata_links WHERE media_id = ? AND provider = 'mangabaka'`, mediaID).Scan(&id)
	if err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	return id
}

func namesOf(t *testing.T, conn *sql.DB, query string, mediaID int64) []string {
	t.Helper()
	rows, err := conn.Query(query, mediaID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func TestImportMatchesTitlesAndResolvesTheirTags(t *testing.T) {
	dump := fakeDump(t, `
		INSERT INTO series (id, authors, published_start_date, status, content_rating, type, cover_url_template) VALUES
			(10, '["Kim"]', '2020-05-01', 'releasing', 'safe', 'manhwa', 'https://cdn.example/w{width}/c.{format}'),
			(11, NULL, '2019', 'completed', 'safe', 'novel', NULL),
			(20, '["Yun Hyun-Seok"]', NULL, 'completed', 'safe', 'manga', NULL),
			(21, '["Someone Else"]', NULL, 'completed', 'safe', 'manga', NULL),
			(30, NULL, NULL, 'hiatus', 'pornographic', 'manga', NULL),
			(40, NULL, NULL, 'completed', 'safe', 'manga', NULL);
		INSERT INTO series_titles (series_id, position, language, traits, title, is_primary) VALUES
			(10, 0, 'en', '["official"]', 'Tower Climber', 1),
			(10, 1, 'ko', '["native"]', '탑 클라이머', 1),
			(11, 0, 'en', '["official"]', 'Tower Climber', 1),
			(20, 0, 'en', '[]', 'Dice', 0),
			(21, 0, 'en', '[]', 'Dice', 0),
			(30, 0, 'ja', '["native"]', 'Something Else Entirely', 1),
			(40, 0, 'en', '["official"]', 'Renamed Upstream', 1);
		INSERT INTO series_sources (series_id, provider, id) VALUES (30, 'anilist', '555');
		INSERT INTO series_merged (id, merged_with) VALUES (39, 40);
		INSERT INTO series_tags (series_id, position, tag_id, is_spoiler, weight) VALUES
			(10, 0, 1, 0, 'defining'), (10, 1, 2, 0, 'core'), (10, 2, 4, 0, 'recurrent'),
			(30, 0, 1, 0, 'defining');
	`)
	conn := ourDB(t, `
		INSERT INTO media (id, external_id, content_type, title, added_at) VALUES
			(1, 'a', 'manga', 'Tower Climber', CURRENT_TIMESTAMP),
			(2, 'b', 'novel', 'Tower Climber', CURRENT_TIMESTAMP),
			(3, 'c', 'manga', 'Dice', CURRENT_TIMESTAMP),
			(4, 'd', 'manga', 'Mistitled By The Source', CURRENT_TIMESTAMP),
			(5, 'e', 'manga', 'Old Name', CURRENT_TIMESTAMP),
			(6, 'f', 'manga', 'Gone Upstream', CURRENT_TIMESTAMP),
			(7, 'g', 'manga', 'Gone But Picked By Hand', CURRENT_TIMESTAMP),
			(8, 'h', 'anime', 'Tower Climber', CURRENT_TIMESTAMP),
			(9, 'i', 'manga', 'Dice', CURRENT_TIMESTAMP),
			(10, 'j', 'manga', 'Tower Climber', CURRENT_TIMESTAMP),
			(11, 'k', 'manga', 'Tower Climber', CURRENT_TIMESTAMP);
		INSERT INTO metadata_dismissed (media_id, provider) VALUES (11, 'mangabaka');
		INSERT INTO media_sources (media_id, kind, package_name, external_id, author, artist) VALUES
			(3, 'extension', 'p', 'c', 'Hyun-Seok Yun (Story)', NULL),
			(1, 'extension', 'p', 'a', NULL, '김작가'),
			(10, 'extension', 'p', 'j', 'Unrelated Writer', NULL);
		INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES
			(4, 'anilist', '555', 1, 0),
			(5, 'mangabaka', '39', 0.9, 0),
			(6, 'mangabaka', '99', 0.9, 0),
			(7, 'mangabaka', '98', 1, 1);
	`)

	res, err := match(context.Background(), conn, dump)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]string{
		1:  "10", // a comic takes the manhwa, not the novel of the same name
		2:  "11",
		3:  "20", // two series named Dice, told apart by who made them
		9:  "",   // two series named Dice and nothing to tell them apart: no guess
		4:  "30", // its AniList entry names the series
		5:  "40", // its old series was merged into another
		6:  "",   // its series is gone
		7:  "98", // picked by hand, so it stays untouched
		8:  "",   // anime aren't matched
		10: "10", // a name written differently elsewhere doesn't rule a series out
		11: "",   // unlinked from MangaBaka by hand
	}
	for id, w := range want {
		if got := linkOf(t, conn, id); got != w {
			t.Errorf("title %d matched %q, want %q", id, got, w)
		}
	}
	if res.Matched != 6 || res.Removed != 1 {
		t.Errorf("result %+v, want 6 matched and 1 removed", res)
	}
	var name, cover string
	if err := conn.QueryRow(`SELECT title, cover_url FROM metadata_links WHERE media_id = 1 AND provider = 'mangabaka'`).Scan(&name, &cover); err != nil {
		t.Fatal(err)
	}
	if name != "Tower Climber" || cover != "https://cdn.example/w480/c.jpg" {
		t.Errorf("match named %q with cover %q, want the series' English title and its cover", name, cover)
	}

	if names := namesOf(t, conn, `SELECT name FROM media_titles WHERE media_id = ? AND origin = 'metadata' AND provider = 'mangabaka'`, 1); !slices.Equal(names, []string{"Tower Climber", "탑 클라이머"}) {
		t.Errorf("names %v, want every name the series goes by", names)
	}
	genres := namesOf(t, conn, `SELECT g.name FROM media_genres mg JOIN genres g ON g.id = mg.genre_id WHERE mg.media_id = ?`, 1)
	if !slices.Equal(genres, []string{"Action", "Sci-Fi"}) {
		t.Errorf("genres %v, want Action and Sci-Fi", genres)
	}
	tags := namesOf(t, conn, `SELECT t.name FROM media_tags mt JOIN tags t ON t.id = mt.tag_id WHERE mt.media_id = ?`, 1)
	if !slices.Equal(tags, []string{"Time Travel"}) {
		t.Errorf("tags %v, want Time Travel, the tag Time Loop was merged into", tags)
	}
	var status, author string
	if err := conn.QueryRow(`SELECT COALESCE(status, ''), COALESCE(author, '') FROM media WHERE id = 1`).Scan(&status, &author); err != nil {
		t.Fatal(err)
	}
	if status != "Ongoing" || author != "Kim" {
		t.Errorf("status %q author %q, want Ongoing and Kim", status, author)
	}
	var adult bool
	if err := conn.QueryRow(`SELECT is_adult FROM metadata_records WHERE media_id = 4 AND provider = 'mangabaka'`).Scan(&adult); err != nil || !adult {
		t.Errorf("adult = %v (%v), want a pornographic series marked adult", adult, err)
	}
}

func TestGuardGivesUpOnSlowOrMeteredConnections(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g := &guard{w: watch{metered: true, speed: true}, size: 200 << 20, start: start, metered: func() bool { return false }}
	g.read = 1 << 20
	if err := g.check(start.Add(probeTime / 2)); err != nil {
		t.Errorf("judged before the probe ended: %v", err)
	}
	if err := g.check(start.Add(probeTime)); err != ErrSlow {
		t.Errorf("1 MB in %s of 200 MB: %v, want ErrSlow", probeTime, err)
	}
	g.read = 50 << 20
	if err := g.check(start.Add(probeTime)); err != nil {
		t.Errorf("50 MB in %s of 200 MB: %v, want it to carry on", probeTime, err)
	}
	g.metered = func() bool { return true }
	if err := g.check(start.Add(probeTime)); err != ErrMetered {
		t.Errorf("after switching to a hotspot: %v, want ErrMetered", err)
	}
	g.w = watch{}
	g.read = 1
	if err := g.check(start.Add(probeTime)); err != nil {
		t.Errorf("a forced download gave up: %v", err)
	}
}

func TestCreatorsAgreeOnAWholeNameOrTwoParts(t *testing.T) {
	cases := []struct {
		ours, theirs string
		agree        bool
	}{
		{"Yun Hyun-Seok", "Hyun-Seok Yun", true},
		{"Greenkyrin, Mak Ellaha", "Green Kyrin", true},
		{"Kaku, Yuuji", "Yuuji Kaku", true},
		{"Chugong (Story), DUBU (Art)", "Chugong", true},
		{"Er Mu", "Er Mu", true},
		{"Fanqi Comics, Sanfan Bear X Zhaoxiayi", "Zhaoxiayi", true},
		{"Kim Dokja", "Kim Sooyoung", false},
		{"Toy Car", "Toika", false},
		{"", "Kim Dokja", false},
		{"Unknown", "Unknown", false},
	}
	for _, c := range cases {
		if got := creatorsOf(c.ours).agree(creatorsOf(c.theirs)); got != c.agree {
			t.Errorf("%q against %q: agree = %v, want %v", c.ours, c.theirs, got, c.agree)
		}
	}
}

func TestNewestPicksTheLatestReadableDumpByDate(t *testing.T) {
	var m manifest
	if err := json.Unmarshal([]byte(`{"days": [
		{"date": "2026-12-27", "schema_version": "2.0", "files": [{"format": "tar.zst", "file": "old.tar.zst"}]},
		{"date": "2026-12-30", "schema_version": "3.0", "files": [{"format": "tar.zst", "file": "future.tar.zst"}]},
		{"date": "2026-12-29", "schema_version": "2.1", "files": [{"format": "zip", "file": "new.zip"}, {"format": "tar.zst", "file": "new.tar.zst"}]},
		{"date": "2026-12-28", "schema_version": "2.0", "files": [{"format": "tar.zst", "file": "mid.tar.zst"}]}
	]}`), &m); err != nil {
		t.Fatal(err)
	}
	f, ok := newest(m)
	if !ok || f.url != fileBase+"new.tar.zst" {
		t.Fatalf("picked %q (%v), want new.tar.zst", f.url, ok)
	}
}

func TestAFailedTryWaitsBeforeTheNext(t *testing.T) {
	now := time.Now()
	if due := (Status{}).nextDue(); due.After(now) {
		t.Errorf("never imported: due %v, want now", due)
	}
	stale := Status{ImportedAt: now.Add(-40 * 24 * time.Hour), AttemptedAt: now.Add(-time.Hour)}
	if due := stale.nextDue(); !due.Equal(stale.AttemptedAt.Add(retryAfter)) {
		t.Errorf("tried an hour ago: due %v, want %v", due, stale.AttemptedAt.Add(retryAfter))
	}
	fresh := Status{ImportedAt: now, AttemptedAt: now}
	if due := fresh.nextDue(); !due.Equal(now.Add(Interval)) {
		t.Errorf("just imported: due %v, want in %s", due, Interval)
	}
}

func TestImportLeavesTitlesChangedMeanwhileAlone(t *testing.T) {
	conn := ourDB(t, `
		INSERT INTO media (id, external_id, content_type, title, added_at) VALUES
			(1, 'a', 'manga', 'Picked Meanwhile', CURRENT_TIMESTAMP),
			(2, 'b', 'manga', 'Unlinked Meanwhile', CURRENT_TIMESTAMP),
			(3, 'c', 'manga', 'Locked Meanwhile', CURRENT_TIMESTAMP),
			(4, 'd', 'manga', 'Deleted Meanwhile', CURRENT_TIMESTAMP),
			(5, 'e', 'manga', 'Untouched', CURRENT_TIMESTAMP);
		INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (3, 'mangabaka', '10', 0.9, 0);
	`)
	// What the import read before anyone changed anything.
	ours := map[int64]*title{1: {id: 1}, 2: {id: 2}, 3: {id: 3, current: 10}, 4: {id: 4}, 5: {id: 5}}
	chosen := map[int64]choice{1: {series: 10, confidence: 0.95}, 2: {series: 10, confidence: 0.95}, 4: {series: 10, confidence: 0.95}, 5: {series: 10, confidence: 0.95}}
	known := map[int64]series{10: {MangaBakaSeries: metadata.MangaBakaSeries{ID: 10, Type: "manhwa", Status: "releasing", ContentRating: "safe"}}}
	if _, err := conn.Exec(`
		INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (1, 'mangabaka', '20', 1, 1);
		INSERT INTO metadata_dismissed (media_id, provider) VALUES (2, 'mangabaka');
		UPDATE metadata_links SET locked = 1 WHERE media_id = 3;
		DELETE FROM media WHERE id = 4;
	`); err != nil {
		t.Fatal(err)
	}

	res, err := write(context.Background(), conn, ours, chosen, []int64{3}, known)
	if err != nil {
		t.Fatal(err)
	}
	for id, w := range map[int64]string{1: "20", 2: "", 3: "10", 5: "10"} {
		if got := linkOf(t, conn, id); got != w {
			t.Errorf("title %d matched %q, want %q", id, got, w)
		}
	}
	if res.Matched != 1 || res.Removed != 0 {
		t.Errorf("result %+v, want only the untouched title counted", res)
	}
}
