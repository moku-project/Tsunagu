package mangabaka

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/metadata"
	"tsunagu/backend/internal/titlematch"
)

const (
	// writeBatch keeps each write short, so the app's own writes aren't held up for long.
	writeBatch = 200
	queryChunk = 500
)

// title is one of ours to match.
type title struct {
	id       int64
	novel    bool
	anilist  int64
	current  int64
	locked   bool
	keys     map[int64]bool
	creators creators
}

type series struct {
	metadata.MangaBakaSeries
	creators creators
}

type candidate struct {
	strength int
	hits     int
	// agree means the title and the series name the same creator.
	agree bool
}

type choice struct {
	series     int64
	confidence float64
	// keep means the title keeps the match it had, and its confidence.
	keep bool
}

// Result is what an import changed.
type Result struct {
	Matched int
	Removed int
}

// match matches our comics and novels against the dump at path and stores what it finds.
func match(ctx context.Context, conn *sql.DB, path string) (Result, error) {
	q := sqlcgen.New(conn)
	ours, err := loadTitles(ctx, q)
	if err != nil {
		return Result{}, err
	}
	dump, err := db.OpenRaw(path)
	if err != nil {
		return Result{}, err
	}
	defer dump.Close()
	var version string
	if err := dump.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		return Result{}, fmt.Errorf("read the dump's schema version: %w", err)
	}
	if !strings.HasPrefix(version, "2.") {
		return Result{}, fmt.Errorf("the dump has schema %s; this server reads 2.x", version)
	}

	merged, err := readMerged(ctx, dump)
	if err != nil {
		return Result{}, err
	}
	byAniList, err := readAniList(ctx, dump, ours)
	if err != nil {
		return Result{}, err
	}
	cands, err := readNames(ctx, dump, ours)
	if err != nil {
		return Result{}, err
	}
	need := map[int64]bool{}
	for _, t := range ours {
		if t.current != 0 {
			need[follow(merged, t.current)] = true
		}
	}
	for _, s := range byAniList {
		need[follow(merged, s)] = true
	}
	for _, cs := range cands {
		for id := range cs {
			need[id] = true
		}
	}
	known, err := readSeries(ctx, dump, need)
	if err != nil {
		return Result{}, err
	}

	chosen := map[int64]choice{}
	var removed []int64
	for _, t := range ours {
		c, ok := decide(t, merged, byAniList, cands[t.id], known)
		switch {
		case ok:
			chosen[t.id] = c
		case t.current != 0 && !t.locked:
			removed = append(removed, t.id)
		}
	}
	ids := map[int64]bool{}
	for _, c := range chosen {
		ids[c.series] = true
	}
	if err := readDetails(ctx, dump, ids, known); err != nil {
		return Result{}, err
	}
	return write(ctx, conn, ours, chosen, removed, known)
}

func loadTitles(ctx context.Context, q *sqlcgen.Queries) (map[int64]*title, error) {
	rows, err := q.ListMediaForMangaBaka(ctx)
	if err != nil {
		return nil, fmt.Errorf("list titles to match: %w", err)
	}
	ours := make(map[int64]*title, len(rows))
	for _, r := range rows {
		t := &title{id: r.ID, novel: r.ContentType == "novel", locked: r.MangabakaLocked != 0, keys: map[int64]bool{}, creators: creatorsOf(r.Creators)}
		t.anilist, _ = strconv.ParseInt(r.AnilistID, 10, 64)
		t.current, _ = strconv.ParseInt(r.MangabakaID, 10, 64)
		for _, k := range nameKeys(r.Title) {
			t.keys[k.key] = true
		}
		ours[r.ID] = t
	}
	names, err := q.ListComicAndNovelNames(ctx)
	if err != nil {
		return nil, fmt.Errorf("list names to match: %w", err)
	}
	for _, n := range names {
		if t := ours[n.MediaID]; t != nil {
			for _, k := range nameKeys(n.Name) {
				t.keys[k.key] = true
			}
		}
	}
	return ours, nil
}

func readMerged(ctx context.Context, dump *sql.DB) (map[int64]int64, error) {
	rows, err := dump.QueryContext(ctx, `SELECT id, merged_with FROM series_merged`)
	if err != nil {
		return nil, fmt.Errorf("read merged series: %w", err)
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var id, into int64
		if err := rows.Scan(&id, &into); err != nil {
			return nil, err
		}
		out[id] = into
	}
	return out, rows.Err()
}

// follow gives the series id was merged into, if it was.
func follow(merged map[int64]int64, id int64) int64 {
	for range 8 {
		into, ok := merged[id]
		if !ok {
			break
		}
		id = into
	}
	return id
}

// readAniList maps our titles' AniList entries to series.
func readAniList(ctx context.Context, dump *sql.DB, ours map[int64]*title) (map[int64]int64, error) {
	want := map[int64]bool{}
	for _, t := range ours {
		if t.anilist != 0 {
			want[t.anilist] = true
		}
	}
	out := map[int64]int64{}
	if len(want) == 0 {
		return out, nil
	}
	rows, err := dump.QueryContext(ctx, `SELECT series_id, id FROM series_sources WHERE provider = 'anilist' AND id GLOB '[0-9]*'`)
	if err != nil {
		return nil, fmt.Errorf("read AniList links: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sid int64
		var raw string
		if err := rows.Scan(&sid, &raw); err != nil {
			return nil, err
		}
		if al, _ := strconv.ParseInt(raw, 10, 64); want[al] {
			if prev, ok := out[al]; !ok || sid < prev {
				out[al] = sid
			}
		}
	}
	return out, rows.Err()
}

// readNames finds, for each of our titles, every series going by one of its names.
func readNames(ctx context.Context, dump *sql.DB, ours map[int64]*title) (map[int64]map[int64]*candidate, error) {
	byKey := map[int64][]*title{}
	for _, t := range ours {
		for k := range t.keys {
			byKey[k] = append(byKey[k], t)
		}
	}
	rows, err := dump.QueryContext(ctx, `SELECT series_id, title,
		CASE WHEN is_primary = 1 OR traits LIKE '%"official"%' OR traits LIKE '%"native"%' THEN 2 ELSE 1 END
		FROM series_titles`)
	if err != nil {
		return nil, fmt.Errorf("read series names: %w", err)
	}
	defer rows.Close()
	type hit struct{ title, series, key int64 }
	seen := map[hit]bool{}
	out := map[int64]map[int64]*candidate{}
	for rows.Next() {
		var sid int64
		var name string
		var strength int
		if err := rows.Scan(&sid, &name, &strength); err != nil {
			return nil, err
		}
		for _, k := range nameKeys(name) {
			s := strength
			if k.stripped {
				s = 0
			}
			for _, t := range byKey[k.key] {
				cs := out[t.id]
				if cs == nil {
					cs = map[int64]*candidate{}
					out[t.id] = cs
				}
				c := cs[sid]
				if c == nil {
					c = &candidate{}
					cs[sid] = c
				}
				c.strength = max(c.strength, s)
				if h := (hit{t.id, sid, k.key}); !seen[h] {
					seen[h] = true
					c.hits++
				}
			}
		}
	}
	return out, rows.Err()
}

func readSeries(ctx context.Context, dump *sql.DB, ids map[int64]bool) (map[int64]series, error) {
	out := make(map[int64]series, len(ids))
	err := inChunks(ids, func(args []any) error {
		rows, err := dump.QueryContext(ctx, `SELECT id, type, status, content_rating, COALESCE(published_start_date, ''),
			COALESCE(authors, '[]'), COALESCE(artists, '[]'), COALESCE(cover_url_template, '')
			FROM series WHERE id IN (?`+strings.Repeat(",?", len(args)-1)+`)`, args...)
		if err != nil {
			return fmt.Errorf("read series: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var s series
			var authors, artists string
			if err := rows.Scan(&s.ID, &s.Type, &s.Status, &s.ContentRating, &s.Published.StartDate, &authors, &artists, &s.Cover.URLTemplate); err != nil {
				return err
			}
			var drew []string
			_ = json.Unmarshal([]byte(authors), &s.Authors)
			_ = json.Unmarshal([]byte(artists), &drew)
			s.creators = creatorsOf(append(slices.Clone(s.Authors), drew...)...)
			out[s.ID] = s
		}
		return rows.Err()
	})
	return out, err
}

// readDetails adds the names and tags of the series in ids, which are only needed for the ones chosen.
func readDetails(ctx context.Context, dump *sql.DB, ids map[int64]bool, known map[int64]series) error {
	return inChunks(ids, func(args []any) error {
		in := `(?` + strings.Repeat(",?", len(args)-1) + `)`
		rows, err := dump.QueryContext(ctx, `SELECT series_id, language, COALESCE(traits, '[]'), title, is_primary
			FROM series_titles WHERE series_id IN `+in+` ORDER BY series_id, position`, args...)
		if err != nil {
			return fmt.Errorf("read series names: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var sid int64
			var t metadata.MangaBakaTitle
			var traits string
			if err := rows.Scan(&sid, &t.Language, &traits, &t.Title, &t.IsPrimary); err != nil {
				return err
			}
			_ = json.Unmarshal([]byte(traits), &t.Traits)
			s := known[sid]
			s.Titles = append(s.Titles, t)
			known[sid] = s
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = dump.QueryContext(ctx, `SELECT st.series_id, t.name, t.is_genre, st.weight, COALESCE(st.is_spoiler, 0)
			FROM series_tags st
			JOIN tags t0 ON t0.id = st.tag_id
			JOIN tags t ON t.id = COALESCE(t0.merged_with, t0.id)
			WHERE st.series_id IN `+in+` ORDER BY st.series_id, st.position`, args...)
		if err != nil {
			return fmt.Errorf("read series tags: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var sid int64
			var t metadata.MangaBakaTag
			if err := rows.Scan(&sid, &t.Name, &t.IsGenre, &t.Weight, &t.IsSpoiler); err != nil {
				return err
			}
			s := known[sid]
			s.Tags = append(s.Tags, t)
			known[sid] = s
		}
		return rows.Err()
	})
}

func inChunks(ids map[int64]bool, fn func([]any) error) error {
	args := make([]any, 0, queryChunk)
	for id := range ids {
		args = append(args, id)
		if len(args) == queryChunk {
			if err := fn(args); err != nil {
				return err
			}
			args = args[:0]
		}
	}
	if len(args) == 0 {
		return nil
	}
	return fn(args)
}

// decide picks a series: the locked match, then the AniList entry.s, then a clear name match, then the current one.
func decide(t *title, merged map[int64]int64, byAniList map[int64]int64, cands map[int64]*candidate, known map[int64]series) (choice, bool) {
	exists := func(id int64) bool { _, ok := known[id]; return ok }
	current := follow(merged, t.current)
	if t.locked {
		return choice{series: current, keep: true}, t.current != 0 && exists(current)
	}
	if sid := follow(merged, byAniList[t.anilist]); t.anilist != 0 && exists(sid) {
		return choice{series: sid, confidence: 1}, true
	}
	type ranked struct {
		id int64
		candidate
	}
	var fit []ranked
	for id, c := range cands {
		if s, ok := known[id]; ok && fits(t, s) {
			c := *c
			c.agree = t.creators.agree(s.creators)
			fit = append(fit, ranked{id, c})
		}
	}
	sort.Slice(fit, func(i, j int) bool {
		if fit[i].candidate != fit[j].candidate {
			return better(fit[i].candidate, fit[j].candidate)
		}
		return fit[i].id < fit[j].id
	})
	// A name match counts only when it beats every other series outright.
	if len(fit) > 0 && (fit[0].strength >= 1 || fit[0].agree) && (len(fit) == 1 || better(fit[0].candidate, fit[1].candidate)) {
		conf := 0.85
		if fit[0].strength == 2 || fit[0].agree {
			conf = 0.95
		}
		return choice{series: fit[0].id, confidence: conf}, true
	}
	if t.current != 0 && exists(current) {
		return choice{series: current, keep: true}, true
	}
	return choice{}, false
}

func better(a, b candidate) bool {
	if a.agree != b.agree {
		return a.agree
	}
	if a.strength != b.strength {
		return a.strength > b.strength
	}
	return a.hits > b.hits
}

// fits reports whether a series is the same kind of work as the title: prose for novels, comics otherwise.
func fits(t *title, s series) bool { return t.novel == (s.Type == "novel") }

// write stores the decisions in batches, leaving any title whose match changed since it was read as it is now.
func write(ctx context.Context, conn *sql.DB, ours map[int64]*title, chosen map[int64]choice, removed []int64,
	known map[int64]series) (Result, error) {
	type op struct {
		media int64
		c     choice
		drop  bool
	}
	ops := make([]op, 0, len(chosen)+len(removed))
	for id, c := range chosen {
		ops = append(ops, op{media: id, c: c})
	}
	for _, id := range removed {
		ops = append(ops, op{media: id, drop: true})
	}
	var res Result
	for start := 0; start < len(ops); start += writeBatch {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return res, err
		}
		q := sqlcgen.New(tx)
		batch := res
		for _, o := range ops[start:min(start+writeBatch, len(ops))] {
			t := ours[o.media]
			now, err := q.GetMetadataStanding(ctx, sqlcgen.GetMetadataStandingParams{MediaID: o.media, Provider: metadata.MangaBakaProvider})
			if err == nil && !t.unchanged(now) {
				continue
			}
			switch {
			case err != nil:
			case o.drop:
				err = metadata.RemoveProvider(ctx, q, o.media, metadata.MangaBakaProvider)
				batch.Removed++
			default:
				conf := o.c.confidence
				if o.c.keep {
					conf = existingConfidence(ctx, q, o.media)
				}
				err = metadata.WriteCandidate(ctx, q, o.media, known[o.c.series].Candidate(), conf, t.locked)
				batch.Matched++
			}
			if err != nil {
				tx.Rollback()
				return res, fmt.Errorf("store the MangaBaka match of title %d: %w", o.media, err)
			}
		}
		if err := tx.Commit(); err != nil {
			return res, err
		}
		res = batch
	}
	return res, nil
}

// unchanged reports whether a title's MangaBaka match is still what the import read.
func (t *title) unchanged(now sqlcgen.GetMetadataStandingRow) bool {
	id := ""
	if t.current != 0 {
		id = strconv.FormatInt(t.current, 10)
	}
	return now.Present && !now.Dismissed && now.ProviderID == id && (now.Locked != 0) == t.locked
}

func existingConfidence(ctx context.Context, q *sqlcgen.Queries, mediaID int64) float64 {
	l, err := q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: metadata.MangaBakaProvider})
	if err != nil {
		return 0.85
	}
	return l.Confidence
}

var bracketed = regexp.MustCompile(`\s*[(\[][^()\[\]]*[)\]]\s*$`)

type nameKey struct {
	key      int64
	stripped bool
}

// nameKeys is how a name is compared: its normalized form, and without a trailing "(Author)" or "[Year]".
func nameKeys(name string) []nameKey {
	var keys []nameKey
	for i, n := range []string{name, bracketed.ReplaceAllString(name, "")} {
		norm := titlematch.Normalize(n)
		if norm == "" {
			continue
		}
		h := fnv.New64a()
		h.Write([]byte(norm))
		k := int64(h.Sum64())
		if len(keys) == 0 || keys[0].key != k {
			keys = append(keys, nameKey{k, i == 1})
		}
	}
	return keys
}
