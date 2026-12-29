package mangabaka

import (
	"archive/tar"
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
)

const (
	manifestURL = "https://api.mangabaka.org/v2/database/manifest.json"
	fileBase    = "https://api.mangabaka.org/v2/database/"
	// The unpacked dump is about 600 MB; this only stops a broken stream filling the disk.
	maxDumpBytes = 8 << 30
	queryChunk   = 500
)

// download is the MangaBaka database: every series, its names, tags and AniList entry.
type download struct{}

// Every is a month: tags change slowly, and the file is about 200 MB.
func (download) Every() time.Duration { return 30 * 24 * time.Hour }

type manifest struct {
	Days []struct {
		Date          string `json:"date"`
		SchemaVersion string `json:"schema_version"`
		Files         []struct {
			Format string `json:"format"`
			File   string `json:"file"`
			Size   int64  `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	} `json:"days"`
}

func (download) Latest(ctx context.Context, client *http.Client) (metadata.File, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return metadata.File{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return metadata.File{}, fmt.Errorf("reach MangaBaka: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return metadata.File{}, fmt.Errorf("fetch the MangaBaka manifest: HTTP %d", resp.StatusCode)
	}
	var m manifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return metadata.File{}, fmt.Errorf("read the MangaBaka manifest: %w", err)
	}
	if f, ok := newest(m); ok {
		return f, nil
	}
	return metadata.File{}, errors.New("MangaBaka lists no dump this server can read")
}

// newest picks the latest dump this server can read, by date, whatever order the manifest lists them in.
func newest(m manifest) (metadata.File, bool) {
	var best metadata.File
	var bestDate string
	for _, d := range m.Days {
		if !strings.HasPrefix(d.SchemaVersion, "2.") || d.Date <= bestDate {
			continue
		}
		for _, f := range d.Files {
			if f.Format == "tar.zst" {
				// The unpacked database is about three times the archive.
				best, bestDate = metadata.File{URL: fileBase + f.File, SHA256: f.SHA256, Size: f.Size, Unpacked: 3 * f.Size}, d.Date
			}
		}
	}
	return best, bestDate != ""
}

// Unpack takes series.sqlite out of the archive as it streams in, so the archive never touches the disk.
func (download) Unpack(ctx context.Context, r io.Reader, dir string) (metadata.Dump, error) {
	// One goroutine, so the decoder never reads ahead of what it hands on.
	dec, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "series.sqlite")
	found, err := extract(tar.NewReader(dec), "series.sqlite", path)
	dec.Close()
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("the MangaBaka dump has no series.sqlite")
	}
	return open(ctx, path)
}

func extract(tr *tar.Reader, name, dest string) (bool, error) {
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if h.Name != name {
			continue
		}
		f, err := os.Create(dest)
		if err != nil {
			return false, err
		}
		n, err := io.Copy(f, io.LimitReader(tr, maxDumpBytes+1))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil && n > maxDumpBytes {
			err = errors.New("the MangaBaka dump's database is too large")
		}
		return err == nil, err
	}
}

// dump reads series.sqlite; merged maps a series to the one it was merged into.
type dump struct {
	db     *sql.DB
	merged map[int64]int64
}

func open(ctx context.Context, path string) (*dump, error) {
	conn, err := db.OpenRaw(path)
	if err != nil {
		return nil, err
	}
	d := &dump{db: conn}
	if err := d.load(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return d, nil
}

func (d *dump) load(ctx context.Context) error {
	var version string
	if err := d.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		return fmt.Errorf("read the dump's schema version: %w", err)
	}
	if !strings.HasPrefix(version, "2.") {
		return fmt.Errorf("the dump has schema %s; this server reads 2.x", version)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT id, merged_with FROM series_merged`)
	if err != nil {
		return fmt.Errorf("read merged series: %w", err)
	}
	defer rows.Close()
	d.merged = map[int64]int64{}
	for rows.Next() {
		var id, into int64
		if err := rows.Scan(&id, &into); err != nil {
			return err
		}
		d.merged[id] = into
	}
	return rows.Err()
}

func (d *dump) Close() error { return d.db.Close() }

// follow gives the series id was merged into, if it was.
func (d *dump) follow(id int64) int64 {
	for range 8 {
		into, ok := d.merged[id]
		if !ok {
			break
		}
		id = into
	}
	return id
}

func (d *dump) Find(providerID string) int64 {
	id, err := strconv.ParseInt(providerID, 10, 64)
	if err != nil {
		return 0
	}
	return d.follow(id)
}

func (d *dump) Names(ctx context.Context, fn func(entry int64, name string, main bool)) error {
	rows, err := d.db.QueryContext(ctx, `SELECT series_id, title,
		is_primary = 1 OR traits LIKE '%"official"%' OR traits LIKE '%"native"%'
		FROM series_titles`)
	if err != nil {
		return fmt.Errorf("read series names: %w", err)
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
	rows, err := d.db.QueryContext(ctx, `SELECT series_id, id FROM series_sources WHERE provider = 'anilist' AND id GLOB '[0-9]*'`)
	if err != nil {
		return fmt.Errorf("read AniList links: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		if al, err := strconv.ParseInt(raw, 10, 64); err == nil {
			fn(d.follow(id), al)
		}
	}
	return rows.Err()
}

func (d *dump) Entries(ctx context.Context, ids []int64) (map[int64]metadata.Entry, error) {
	out := make(map[int64]metadata.Entry, len(ids))
	err := inChunks(ids, func(in string, args []any) error {
		rows, err := d.db.QueryContext(ctx, `SELECT id, type, COALESCE(authors, '[]'), COALESCE(artists, '[]')
			FROM series WHERE id IN `+in, args...)
		if err != nil {
			return fmt.Errorf("read series: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var kind, authors, artists string
			if err := rows.Scan(&id, &kind, &authors, &artists); err != nil {
				return err
			}
			var wrote, drew []string
			_ = json.Unmarshal([]byte(authors), &wrote)
			_ = json.Unmarshal([]byte(artists), &drew)
			e := metadata.Entry{Kind: metadata.Manga, Creators: append(wrote, drew...)}
			if kind == "novel" {
				e.Kind = metadata.Novel
			}
			out[id] = e
		}
		return rows.Err()
	})
	return out, err
}

func (d *dump) Candidates(ctx context.Context, ids []int64) (map[int64]metadata.Candidate, error) {
	known := make(map[int64]*series, len(ids))
	err := inChunks(ids, func(in string, args []any) error {
		if err := d.readSeries(ctx, in, args, known); err != nil {
			return err
		}
		if err := d.readTitles(ctx, in, args, known); err != nil {
			return err
		}
		return d.readTags(ctx, in, args, known)
	})
	out := make(map[int64]metadata.Candidate, len(known))
	for id, s := range known {
		out[id] = s.candidate()
	}
	return out, err
}

func (d *dump) readSeries(ctx context.Context, in string, args []any, known map[int64]*series) error {
	rows, err := d.db.QueryContext(ctx, `SELECT id, type, status, content_rating, COALESCE(published_start_date, ''),
		COALESCE(authors, '[]'), COALESCE(cover_url_template, '')
		FROM series WHERE id IN `+in, args...)
	if err != nil {
		return fmt.Errorf("read series: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		s := &series{}
		var authors string
		if err := rows.Scan(&s.ID, &s.Type, &s.Status, &s.ContentRating, &s.Published.StartDate, &authors, &s.Cover.URLTemplate); err != nil {
			return err
		}
		_ = json.Unmarshal([]byte(authors), &s.Authors)
		known[s.ID] = s
	}
	return rows.Err()
}

func (d *dump) readTitles(ctx context.Context, in string, args []any, known map[int64]*series) error {
	rows, err := d.db.QueryContext(ctx, `SELECT series_id, language, COALESCE(traits, '[]'), title, is_primary
		FROM series_titles WHERE series_id IN `+in+` ORDER BY series_id, position`, args...)
	if err != nil {
		return fmt.Errorf("read series names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var t seriesTitle
		var traits string
		if err := rows.Scan(&id, &t.Language, &traits, &t.Title, &t.IsPrimary); err != nil {
			return err
		}
		_ = json.Unmarshal([]byte(traits), &t.Traits)
		if s := known[id]; s != nil {
			s.Titles = append(s.Titles, t)
		}
	}
	return rows.Err()
}

func (d *dump) readTags(ctx context.Context, in string, args []any, known map[int64]*series) error {
	rows, err := d.db.QueryContext(ctx, `SELECT st.series_id, t.name, t.is_genre, st.weight, COALESCE(st.is_spoiler, 0)
		FROM series_tags st
		JOIN tags t0 ON t0.id = st.tag_id
		JOIN tags t ON t.id = COALESCE(t0.merged_with, t0.id)
		WHERE st.series_id IN `+in+` ORDER BY st.series_id, st.position`, args...)
	if err != nil {
		return fmt.Errorf("read series tags: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var t seriesTag
		if err := rows.Scan(&id, &t.Name, &t.IsGenre, &t.Weight, &t.IsSpoiler); err != nil {
			return err
		}
		if s := known[id]; s != nil {
			s.Tags = append(s.Tags, t)
		}
	}
	return rows.Err()
}

// inChunks runs fn over ids a chunk at a time, with the chunk's "(?,?,…)" and its arguments.
func inChunks(ids []int64, fn func(in string, args []any) error) error {
	for start := 0; start < len(ids); start += queryChunk {
		chunk := ids[start:min(start+queryChunk, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		if err := fn(`(?`+strings.Repeat(",?", len(chunk)-1)+`)`, args); err != nil {
			return err
		}
	}
	return nil
}
