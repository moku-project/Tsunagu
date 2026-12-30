package animedb

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/metadata"
	"tsunagu/backend/internal/tagvocab"
	"tsunagu/backend/internal/titlematch"
)

const (
	// repo carries on the original manami-project database, archived in July 2026.
	repo       = "https://github.com/cedya77/anime-offline-database"
	releaseURL = "https://api.github.com/repos/cedya77/anime-offline-database/releases/latest"
	assetName  = "anime-offline-database.jsonl.zst"
	dbFile     = "anime.sqlite"
	// The unpacked file is about 60 MB; this only stops a broken stream filling the disk.
	maxBytes      = 1 << 30
	anilistPrefix = "https://anilist.co/anime/"
)

// preferred are the sites whose page names an entry, in order; every entry is listed on at least one site.
var preferred = []string{anilistPrefix, "https://myanimelist.net/anime/", "https://kitsu.app/anime/", "https://anidb.net/anime/"}

type download struct{}

// Every is a week, as often as the database is published.
func (download) Every() time.Duration { return 7 * 24 * time.Hour }

type release struct {
	Assets []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func (download) Latest(ctx context.Context, client *http.Client) (metadata.File, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseURL, nil)
	if err != nil {
		return metadata.File{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return metadata.File{}, fmt.Errorf("reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return metadata.File{}, fmt.Errorf("fetch the latest anime database release: HTTP %d", resp.StatusCode)
	}
	var r release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return metadata.File{}, fmt.Errorf("read the latest anime database release: %w", err)
	}
	for _, a := range r.Assets {
		if a.Name != assetName {
			continue
		}
		sum, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok {
			return metadata.File{}, errors.New("the latest anime database release lists no checksum")
		}
		// The database unpacks to about ten times the file, and its names and sites take a little more.
		return metadata.File{URL: a.URL, SHA256: sum, Size: a.Size, Unpacked: 15 * a.Size}, nil
	}
	return metadata.File{}, fmt.Errorf("the latest anime database release has no %s", assetName)
}

// Unpack writes the entries into a database as the file streams in, so the file never touches the disk.
func (download) Unpack(ctx context.Context, r io.Reader, dir string) (metadata.Dump, error) {
	dec, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	path := filepath.Join(dir, dbFile)
	if err := build(ctx, io.LimitReader(dec, maxBytes), path); err != nil {
		return nil, err
	}
	return open(ctx, path)
}

func (download) Open(ctx context.Context, dir string) (metadata.Dump, error) {
	path := filepath.Join(dir, dbFile)
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return open(ctx, path)
}

// entry is one line of the file; the first line describes the file and lists no sites.
type entry struct {
	Sources  []string           `json:"sources"`
	Title    string             `json:"title"`
	Status   string             `json:"status"`
	Season   struct{ Year int } `json:"animeSeason"`
	Picture  string             `json:"picture"`
	Synonyms []string           `json:"synonyms"`
	Studios  []string           `json:"studios"`
	Tags     []string           `json:"tags"`
}

func build(ctx context.Context, r io.Reader, path string) error {
	conn, err := db.OpenRaw(path)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE anime (id INTEGER PRIMARY KEY, data TEXT NOT NULL);
		CREATE TABLE names (anime INTEGER NOT NULL, name TEXT NOT NULL, main INTEGER NOT NULL);
		CREATE TABLE sources (url TEXT PRIMARY KEY, anime INTEGER NOT NULL) WITHOUT ROWID;`); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	var id int64
	for sc.Scan() {
		var e entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return fmt.Errorf("read anime %d: %w", id+1, err)
		}
		if len(e.Sources) == 0 {
			continue
		}
		id++
		if _, err := tx.ExecContext(ctx, `INSERT INTO anime VALUES (?, ?)`, id, sc.Text()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO names VALUES (?, ?, 1)`, id, e.Title); err != nil {
			return err
		}
		for _, n := range e.Synonyms {
			if _, err := tx.ExecContext(ctx, `INSERT INTO names VALUES (?, ?, 0)`, id, n); err != nil {
				return err
			}
		}
		for _, u := range e.Sources {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sources VALUES (?, ?)`, u, id); err != nil {
				return err
			}
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("read the anime database: %w", err)
	}
	if id == 0 {
		return errors.New("the anime database lists no anime")
	}
	return tx.Commit()
}

type dump struct{ db *sql.DB }

func open(ctx context.Context, path string) (*dump, error) {
	conn, err := db.OpenRaw(path)
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `SELECT 1 FROM anime LIMIT 1`); err != nil {
		conn.Close()
		return nil, fmt.Errorf("read the anime database: %w", err)
	}
	return &dump{db: conn}, nil
}

func (d *dump) Close() error { return d.db.Close() }

func (d *dump) Names(ctx context.Context, fn func(entry int64, name string, main bool)) error {
	rows, err := d.db.QueryContext(ctx, `SELECT anime, name, main FROM names`)
	if err != nil {
		return fmt.Errorf("read anime names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		var main bool
		if err := rows.Scan(&id, &name, &main); err != nil {
			return err
		}
		fn(id, name, main)
	}
	return rows.Err()
}

func (d *dump) AniList(ctx context.Context, fn func(entry, anilist int64)) error {
	rows, err := d.db.QueryContext(ctx, `SELECT anime, url FROM sources WHERE url LIKE ? || '%'`, anilistPrefix)
	if err != nil {
		return fmt.Errorf("read AniList links: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var url string
		if err := rows.Scan(&id, &url); err != nil {
			return err
		}
		if al, err := strconv.ParseInt(strings.TrimPrefix(url, anilistPrefix), 10, 64); err == nil {
			fn(id, al)
		}
	}
	return rows.Err()
}

// Find goes by any site the entry lists, so a match stays put when the entry gains a site that names it.
func (d *dump) Find(ctx context.Context, providerID string) (int64, error) {
	var id int64
	err := d.db.QueryRowContext(ctx, `SELECT anime FROM sources WHERE url = ?`, providerID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (d *dump) Entries(ctx context.Context, ids []int64) (map[int64]metadata.Entry, error) {
	out := make(map[int64]metadata.Entry, len(ids))
	err := d.each(ctx, ids, func(id int64, e entry) {
		out[id] = metadata.Entry{Kind: metadata.Anime, Creators: e.Studios}
	})
	return out, err
}

func (d *dump) Candidates(ctx context.Context, ids []int64) (map[int64]metadata.Candidate, error) {
	out := make(map[int64]metadata.Candidate, len(ids))
	err := d.each(ctx, ids, func(id int64, e entry) { out[id] = e.candidate() })
	return out, err
}

func (d *dump) each(ctx context.Context, ids []int64, fn func(int64, entry)) error {
	return db.InChunks(ids, func(in string, args []any) error {
		rows, err := d.db.QueryContext(ctx, `SELECT id, data FROM anime WHERE id IN `+in, args...)
		if err != nil {
			return fmt.Errorf("read anime: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var data string
			if err := rows.Scan(&id, &data); err != nil {
				return err
			}
			var e entry
			if err := json.Unmarshal([]byte(data), &e); err != nil {
				return fmt.Errorf("read anime %d: %w", id, err)
			}
			fn(id, e)
		}
		return rows.Err()
	})
}

func (e entry) id() string {
	for _, p := range preferred {
		for _, s := range e.Sources {
			if strings.HasPrefix(s, p) {
				return s
			}
		}
	}
	return e.Sources[0]
}

func (e entry) candidate() metadata.Candidate {
	id := e.id()
	c := metadata.Candidate{
		Provider:     Key,
		ProviderID:   id,
		URL:          id,
		PrimaryTitle: e.Title,
		CoverURL:     e.Picture,
		Status:       statusOf(e.Status),
		StartYear:    e.Season.Year,
		Authors:      e.Studios,
		Names:        []titlematch.Name{{Text: e.Title, Kind: "romaji"}},
	}
	for _, s := range e.Sources {
		if al, ok := strings.CutPrefix(s, anilistPrefix); ok {
			c.AniListID = al
		}
	}
	for _, n := range e.Synonyms {
		c.Names = append(c.Names, titlematch.Name{Text: n, Kind: "synonym"})
	}
	// Its tags are pooled from many sites, too loosely to name genres; titles nobody else names genres for take them from these.
	seen := map[string]bool{}
	for _, raw := range e.Tags {
		t, ok := tagvocab.Canonical(raw)
		if !ok || seen[t.Name] {
			continue
		}
		seen[t.Name] = true
		c.Tags = append(c.Tags, metadata.Tag{Name: t.Name})
		c.IsAdult = c.IsAdult || t.Name == "Hentai"
	}
	return c
}

func statusOf(s string) string {
	switch s {
	case "FINISHED":
		return "Completed"
	case "ONGOING":
		return "Ongoing"
	case "UPCOMING":
		return "Upcoming"
	}
	return ""
}
