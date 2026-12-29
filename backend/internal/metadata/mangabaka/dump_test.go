package mangabaka

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/metadata/dataset"
	"tsunagu/backend/internal/titles"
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
	if err := titles.SetProviderOrder(context.Background(), sqlcgen.New(conn), []string{"anilist", Key}); err != nil {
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

	d, err := open(context.Background(), dump)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	res, err := dataset.Match(context.Background(), conn, Source(), d)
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
	// The first import names title 5, so the next finds it by name; after that nothing changes.
	var again dataset.Result
	for range 2 {
		if again, err = dataset.Match(context.Background(), conn, Source(), d); err != nil {
			t.Fatal(err)
		}
	}
	if again.Matched != 0 || again.Removed != 0 || again.Held != res.Held {
		t.Errorf("importing the same database again gave %+v, want nothing rewritten and %d still matched", again, res.Held)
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
	if !ok || f.URL != fileBase+"new.tar.zst" {
		t.Fatalf("picked %q (%v), want new.tar.zst", f.URL, ok)
	}
}
