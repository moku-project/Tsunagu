package dataset

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/metadata"
	"tsunagu/backend/internal/titlematch"
	"tsunagu/backend/internal/titles"
)

const (
	// writeBatch keeps each write short, so the app's own writes aren't held up for long.
	writeBatch = 200
	// A name match is this sure, or sureName when it's a main name or the creators agree.
	nameScore = 0.85
	sureName  = 0.95
)

// title is one of ours to match.
type title struct {
	id      int64
	kind    metadata.ContentType
	anilist int64
	// stored is the match it has, current the entry that match points to now.
	stored     string
	current    int64
	confidence float64
	locked     bool
	keys       map[int64]bool
	creators   creators
}

type candidate struct {
	strength int
	hits     int
	// agree means the title and the entry name the same creator.
	agree bool
}

type choice struct {
	entry      int64
	confidence float64
}

// Result is what an import changed; Held is every title matched once it's done, changed or not.
type Result struct {
	Held    int
	Matched int
	Removed int
	// matched are the titles it matched.
	matched []int64
}

// Match matches the titles a source covers against its dump, and stores what it finds.
func Match(ctx context.Context, conn *sql.DB, src metadata.Source, d metadata.Dump) (Result, error) {
	ours, err := loadTitles(ctx, sqlcgen.New(conn), src, nil)
	if err != nil {
		return Result{}, err
	}
	byAniList, err := readAniList(ctx, d, ours)
	if err != nil {
		return Result{}, err
	}
	cands, err := readNames(ctx, d, ours)
	if err != nil {
		return Result{}, err
	}
	return settle(ctx, conn, src, d, ours, byAniList, cands)
}

// settle decides each title's match from the entries found for it, and stores the decisions.
func settle(ctx context.Context, conn *sql.DB, src metadata.Source, d metadata.Dump, ours map[int64]*title,
	byAniList map[int64]int64, cands tally) (Result, error) {
	for _, t := range ours {
		if t.stored != "" {
			cur, err := d.Find(ctx, t.stored)
			if err != nil {
				return Result{}, fmt.Errorf("find the stored match of title %d: %w", t.id, err)
			}
			t.current = cur
		}
	}
	need := map[int64]bool{}
	for _, t := range ours {
		if t.current != 0 {
			need[t.current] = true
		}
	}
	for _, e := range byAniList {
		need[e] = true
	}
	for _, cs := range cands {
		for id := range cs {
			need[id] = true
		}
	}
	entries, err := d.Entries(ctx, slices.Collect(maps.Keys(need)))
	if err != nil {
		return Result{}, err
	}
	known := make(map[int64]entry, len(entries))
	for id, e := range entries {
		known[id] = entry{kind: e.Kind, creators: creatorsOf(e.Creators...)}
	}

	chosen := map[int64]choice{}
	var removed []int64
	for _, t := range ours {
		c, ok := decide(t, byAniList, cands[t.id], known)
		switch {
		case ok:
			chosen[t.id] = c
		case t.stored != "" && !t.locked:
			removed = append(removed, t.id)
		}
	}
	ids := map[int64]bool{}
	for _, c := range chosen {
		ids[c.entry] = true
	}
	matches, err := d.Candidates(ctx, slices.Collect(maps.Keys(ids)))
	if err != nil {
		return Result{}, err
	}
	res, err := write(ctx, conn, src.Key, ours, chosen, removed, matches)
	res.Held = len(chosen)
	return res, err
}

type entry struct {
	kind     metadata.ContentType
	creators creators
}

// loadTitles reads the titles worth matching among ids, or every title the source covers when ids is nil.
func loadTitles(ctx context.Context, q *sqlcgen.Queries, src metadata.Source, ids []int64) (map[int64]*title, error) {
	kinds, _ := json.Marshal(src.Covers)
	if ids == nil {
		var err error
		if ids, err = q.ListMediaIDsOfKinds(ctx, string(kinds)); err != nil {
			return nil, fmt.Errorf("list titles to match: %w", err)
		}
	}
	idList, _ := json.Marshal(ids)
	rows, err := q.ListMediaToMatch(ctx, sqlcgen.ListMediaToMatchParams{Anilist: metadata.AniList, Ids: string(idList), Provider: src.Key, Kinds: string(kinds)})
	if err != nil {
		return nil, fmt.Errorf("list titles to match: %w", err)
	}
	ours := make(map[int64]*title, len(rows))
	for _, r := range rows {
		t := &title{id: r.ID, kind: metadata.ContentType(r.ContentType), stored: r.ProviderID, confidence: r.Confidence,
			locked: r.Locked != 0, keys: map[int64]bool{}, creators: creatorsOf(r.Creators)}
		t.anilist, _ = strconv.ParseInt(r.AnilistID, 10, 64)
		for _, k := range nameKeys(r.Title) {
			t.keys[k.key] = true
		}
		ours[r.ID] = t
	}
	names, err := q.ListNamesToMatch(ctx, string(idList))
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

// readAniList maps our titles' AniList entries to the dump's.
func readAniList(ctx context.Context, d metadata.Dump, ours map[int64]*title) (map[int64]int64, error) {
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
	err := d.AniList(ctx, func(e, al int64) {
		if prev, ok := out[al]; want[al] && (!ok || e < prev) {
			out[al] = e
		}
	})
	return out, err
}

// tally is, per title, the entries going by one of its names.
type tally map[int64]map[int64]*candidate

// add counts one of a title's names that an entry goes by; each name counts once.
func (tl tally) add(t, e int64, strength int) {
	cs := tl[t]
	if cs == nil {
		cs = map[int64]*candidate{}
		tl[t] = cs
	}
	c := cs[e]
	if c == nil {
		c = &candidate{}
		cs[e] = c
	}
	c.strength = max(c.strength, strength)
	c.hits++
}

// strength is how much a name match counts: little without its bracketed part, most for a main name.
func strength(k nameKey, main bool) int {
	switch {
	case k.stripped:
		return 0
	case main:
		return 2
	}
	return 1
}

func byKey(ours map[int64]*title) map[int64][]*title {
	out := map[int64][]*title{}
	for _, t := range ours {
		for k := range t.keys {
			out[k] = append(out[k], t)
		}
	}
	return out
}

// readNames finds, for each of our titles, every entry going by one of its names.
func readNames(ctx context.Context, d metadata.Dump, ours map[int64]*title) (tally, error) {
	titlesOf := byKey(ours)
	type hit struct{ title, entry, key int64 }
	seen := map[hit]bool{}
	out := tally{}
	err := d.Names(ctx, func(e int64, name string, main bool) {
		for _, k := range nameKeys(name) {
			s := strength(k, main)
			for _, t := range titlesOf[k.key] {
				if h := (hit{t.id, e, k.key}); seen[h] {
					c := out[t.id][e]
					c.strength = max(c.strength, s)
				} else {
					seen[h] = true
					out.add(t.id, e, s)
				}
			}
		}
	})
	return out, err
}

// decide picks an entry: the locked match, then the AniList entry's, then a clear name match, then the current one.
func decide(t *title, byAniList map[int64]int64, cands map[int64]*candidate, known map[int64]entry) (choice, bool) {
	_, exists := known[t.current]
	if t.locked {
		return choice{entry: t.current, confidence: t.confidence}, exists
	}
	if e, ok := byAniList[t.anilist]; ok && t.anilist != 0 {
		if _, found := known[e]; found {
			return choice{entry: e, confidence: 1}, true
		}
	}
	type ranked struct {
		id int64
		candidate
	}
	var fit []ranked
	for id, c := range cands {
		if e, ok := known[id]; ok && e.kind == t.kind {
			c := *c
			c.agree = t.creators.agree(e.creators)
			fit = append(fit, ranked{id, c})
		}
	}
	sort.Slice(fit, func(i, j int) bool {
		if fit[i].candidate != fit[j].candidate {
			return better(fit[i].candidate, fit[j].candidate)
		}
		return fit[i].id < fit[j].id
	})
	// A name match counts only when it beats every other entry outright.
	if len(fit) > 0 && (fit[0].strength >= 1 || fit[0].agree) && (len(fit) == 1 || better(fit[0].candidate, fit[1].candidate)) {
		conf := nameScore
		if fit[0].strength == 2 || fit[0].agree {
			conf = sureName
		}
		return choice{entry: fit[0].id, confidence: conf}, true
	}
	if exists {
		return choice{entry: t.current, confidence: t.confidence}, true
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

// op is one title's decision: a match to store, or one to drop.
type op struct {
	media int64
	c     choice
	drop  bool
}

// write stores the decisions in batches, leaving any title whose match changed since it was read as it is now.
func write(ctx context.Context, conn *sql.DB, provider string, ours map[int64]*title, chosen map[int64]choice, removed []int64,
	matches map[int64]metadata.Candidate) (Result, error) {
	ops := make([]op, 0, len(chosen)+len(removed))
	for id, c := range chosen {
		ops = append(ops, op{media: id, c: c})
	}
	for _, id := range removed {
		ops = append(ops, op{media: id, drop: true})
	}
	var res Result
	for start := 0; start < len(ops); start += writeBatch {
		if start > 0 && !db.LetWritersIn(ctx) {
			return res, ctx.Err()
		}
		if err := writeOps(ctx, conn, provider, ours, ops[start:min(start+writeBatch, len(ops))], matches, &res); err != nil {
			return res, err
		}
	}
	return res, nil
}

// writeOps stores one batch in one transaction, and counts it once it's committed.
func writeOps(ctx context.Context, conn *sql.DB, provider string, ours map[int64]*title, ops []op,
	matches map[int64]metadata.Candidate, res *Result) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := sqlcgen.New(tx)
	var batch Result
	for _, o := range ops {
		t := ours[o.media]
		now, err := q.GetMetadataStanding(ctx, sqlcgen.GetMetadataStandingParams{MediaID: o.media, Provider: provider})
		if err != nil {
			return err
		}
		if !t.unchanged(now) {
			continue
		}
		if o.drop {
			err = titles.RemoveMetadata(ctx, q, o.media, provider)
			batch.Removed++
		} else if c, ok := matches[o.c.entry]; ok {
			if now.ProviderID == c.ProviderID && now.Confidence == o.c.confidence && now.Digest == c.Digest() {
				continue
			}
			err = metadata.WriteCandidate(ctx, q, o.media, c, o.c.confidence, t.locked)
			batch.Matched++
			batch.matched = append(batch.matched, o.media)
		}
		if err != nil {
			return fmt.Errorf("store the %s match of title %d: %w", provider, o.media, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	res.Matched += batch.Matched
	res.Removed += batch.Removed
	res.matched = append(res.matched, batch.matched...)
	return nil
}

// unchanged reports whether a title's match is still what the import read.
func (t *title) unchanged(now sqlcgen.GetMetadataStandingRow) bool {
	return now.Present && !now.Dismissed && now.ProviderID == t.stored && (now.Locked != 0) == t.locked
}

var bracketed = regexp.MustCompile(`\s*[(\[][^()\[\]]*[)\]]\s*$`)

type nameKey struct {
	key      int64
	stripped bool
}

// nameKeys is how a name is compared: normalized with spaces dropped, as romaji spacing varies, and without a trailing "(Author)" or "[Year]".
func nameKeys(name string) []nameKey {
	var keys []nameKey
	for i, n := range []string{name, bracketed.ReplaceAllString(name, "")} {
		norm := strings.ReplaceAll(titlematch.Normalize(n), " ", "")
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
