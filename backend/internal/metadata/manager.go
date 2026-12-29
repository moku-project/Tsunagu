package metadata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titlematch"
	"tsunagu/backend/internal/titles"
	"tsunagu/backend/internal/tracker"
)

type matchOutcome int

const (
	matchOutcomeError matchOutcome = iota
	matchOutcomeNoMatch
	matchOutcomeMatched
)

type Recomputer interface {
	RecomputeMedia(ctx context.Context, mediaID int64) error
}

// Local matches titles against a source's database kept on disk.
type Local interface {
	// MatchTitles matches those of ids with no match yet, and gives the ones it matched; none when nothing is kept.
	MatchTitles(ctx context.Context, ids []int64) []int64
}

// Manager matches titles with the server's sources, listed in the order their details win.
type Manager struct {
	db        *sql.DB
	q         *sqlcgen.Queries
	sources   []Source
	recompute Recomputer
	locals    map[string]Local

	stored    chan struct{}
	pendingMu sync.Mutex
	pending   map[int64]bool
}

func NewManager(db *sql.DB, q *sqlcgen.Queries, sources []Source, r Recomputer) *Manager {
	return &Manager{db: db, q: q, sources: sources, recompute: r, locals: map[string]Local{}, stored: make(chan struct{}, 1), pending: map[int64]bool{}}
}

// Stored queues titles just stored for RunLocalMatching.
func (m *Manager) Stored(ids []int64) {
	m.pendingMu.Lock()
	for _, id := range ids {
		m.pending[id] = true
	}
	m.pendingMu.Unlock()
	select {
	case m.stored <- struct{}{}:
	default:
	}
}

// RunLocalMatching matches queued titles against the kept databases, one batch at a time, until ctx ends.
func (m *Manager) RunLocalMatching(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stored:
		}
		m.pendingMu.Lock()
		ids := slices.Collect(maps.Keys(m.pending))
		clear(m.pending)
		m.pendingMu.Unlock()
		m.MatchLocally(ctx, ids)
	}
}

// UseLocal tries a source's kept database before looking titles up online; call it before matching starts.
func (m *Manager) UseLocal(key string, l Local) { m.locals[key] = l }

// SettingKey is where a source keeps one of its settings.
func SettingKey(source, name string) string { return "source." + source + "." + name }

func (m *Manager) Sources() []Source { return m.sources }

func (m *Manager) Source(key string) (Source, error) {
	for _, s := range m.sources {
		if s.Key == key {
			return s, nil
		}
	}
	return Source{}, fmt.Errorf("unknown metadata source %q", key)
}

// lookup is a source that can look up single titles.
func (m *Manager) lookup(ctx context.Context, key string) (Source, error) {
	src, err := m.Source(key)
	switch {
	case err != nil:
		return src, err
	case src.Lookup == nil:
		return src, fmt.Errorf("%s can't look up single titles", src.Label)
	case !m.Enabled(ctx, src):
		return src, fmt.Errorf("%s is switched off", src.Label)
	}
	return src, nil
}

// Enabled reports whether a source is on; only optional sources can be off.
func (m *Manager) Enabled(ctx context.Context, src Source) bool {
	on, _ := m.Switch(ctx, src, "enabled")
	return on
}

// Switch reads one of a source's switches, "enabled" or "keep"; an error means it couldn't be read.
func (m *Manager) Switch(ctx context.Context, src Source, name string) (bool, error) {
	switch {
	case name == "enabled" && !src.Optional:
		return true, nil
	case name == "keep" && src.Download == nil:
		return false, nil
	}
	v, err := m.q.GetSetting(ctx, SettingKey(src.Key, name))
	if errors.Is(err, sql.ErrNoRows) {
		return name == "enabled" && src.OnByDefault, nil
	}
	return v == "1", err
}

func (m *Manager) SetEnabled(ctx context.Context, key string, on bool) error {
	src, err := m.Source(key)
	if err != nil {
		return err
	}
	if !src.Optional {
		return fmt.Errorf("%s can't be switched off", src.Label)
	}
	return m.setFlag(ctx, src, "enabled", on)
}

func (m *Manager) SetKeep(ctx context.Context, key string, on bool) error {
	src, err := m.Source(key)
	if err != nil {
		return err
	}
	if src.Download == nil {
		return fmt.Errorf("%s publishes no database to keep", src.Label)
	}
	return m.setFlag(ctx, src, "keep", on)
}

func (m *Manager) setFlag(ctx context.Context, src Source, name string, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	return m.q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: SettingKey(src.Key, name), Value: v})
}

// AutoEnrich looks a title up on every source that may match it automatically, in order, so later ones can follow its AniList match.
func (m *Manager) AutoEnrich(ctx context.Context, mediaID int64) error {
	for _, src := range m.sources {
		if src.Lookup != nil && m.Enabled(ctx, src) {
			m.autoMatch(ctx, mediaID, src, true)
		}
	}
	return nil
}

// MatchLocally matches titles against every kept database, so even titles only browsed get their genres and tags at once.
func (m *Manager) MatchLocally(ctx context.Context, ids []int64) {
	for _, src := range m.sources {
		if l := m.locals[src.Key]; l != nil && m.Enabled(ctx, src) {
			for _, id := range l.MatchTitles(ctx, ids) {
				m.rerank(id)
			}
		}
	}
}

// autoMatch looks a title up on a source unless it's matched or unlinked there; patient skips titles missed lately.
func (m *Manager) autoMatch(ctx context.Context, mediaID int64, src Source, patient bool) {
	media, err := m.q.GetMedia(ctx, mediaID)
	if err != nil || !src.covers(contentTypeOf(media)) || !m.mayAutoMatch(ctx, mediaID, src.Key) {
		return
	}
	if l := m.locals[src.Key]; l != nil && len(l.MatchTitles(ctx, []int64{mediaID})) > 0 {
		go m.rerank(mediaID)
		return
	}
	if patient {
		if missed, err := m.q.MissedMetadataLately(ctx, sqlcgen.MissedMetadataLatelyParams{MediaID: mediaID, Provider: src.Key}); err != nil || missed {
			return
		}
	}
	_, _ = m.tryMatch(ctx, media, src)
}

// tryMatch searches a source for a title and stores a confident match. A title it can't match, or can't store, counts as a miss.
func (m *Manager) tryMatch(ctx context.Context, media sqlcgen.Medium, src Source) (matchOutcome, error) {
	best, score, err := m.findMatch(ctx, media, src)
	if err != nil {
		log.Printf("metadata: search %s for %q: %v", src.Key, media.Title, err)
		return matchOutcomeError, err
	}
	if score < AutoApplyScore {
		m.miss(ctx, media.ID, src)
		return matchOutcomeNoMatch, nil
	}
	if src.PartialSearch {
		full, err := src.Lookup.Fetch(ctx, best.ProviderID)
		if err != nil {
			log.Printf("metadata: fetch %s match for media %d: %v", src.Key, media.ID, err)
			return matchOutcomeError, err
		}
		best = *full
	}
	if _, err := m.applyCandidate(ctx, media.ID, best, score, false); err != nil {
		log.Printf("metadata: store %s match for media %d: %v", src.Key, media.ID, err)
		m.miss(ctx, media.ID, src)
		return matchOutcomeNoMatch, nil
	}
	return matchOutcomeMatched, nil
}

func (m *Manager) miss(ctx context.Context, mediaID int64, src Source) {
	if err := m.q.RecordMetadataMiss(ctx, sqlcgen.RecordMetadataMissParams{MediaID: mediaID, Provider: src.Key}); err != nil {
		log.Printf("metadata: record a %s miss for media %d: %v", src.Key, mediaID, err)
	}
}

const maxSearches = 3

// findMatch searches a source by the title's names; an entry tied to the title's AniList match wins outright.
func (m *Manager) findMatch(ctx context.Context, media sqlcgen.Medium, src Source) (Candidate, float64, error) {
	if src.Key == AniList {
		if id, err := m.q.TiedAniListID(ctx, media.ID); err == nil && id != "" {
			c, err := src.Lookup.Fetch(ctx, id)
			if err != nil {
				return Candidate{}, 0, err
			}
			return *c, 1, nil
		}
	}
	names := []string{media.Title}
	if rows, err := m.q.ListTitleNames(ctx, media.ID); err == nil {
		for _, r := range rows {
			if r.Origin == titles.OriginSource {
				names = append(names, r.Name)
			}
		}
	}
	aniList := ""
	if src.Key != AniList {
		if l, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: media.ID, Provider: AniList}); err == nil {
			aniList = l.ProviderID
		}
	}
	var best Candidate
	bestScore := 0.0
	searched := map[string]bool{}
	for _, name := range names {
		key := titlematch.Normalize(name)
		if key == "" || searched[key] {
			continue
		}
		if len(searched) == maxSearches {
			break
		}
		searched[key] = true
		cands, err := src.Lookup.Search(ctx, name, contentTypeOf(media))
		if err != nil {
			return best, bestScore, err
		}
		for _, c := range cands {
			if aniList != "" && c.AniListID == aniList {
				return c, 1, nil
			}
		}
		if c, s := bestMatch(names, cands); s > bestScore {
			best, bestScore = c, s
		}
		if bestScore >= AutoApplyScore {
			break
		}
	}
	return best, bestScore, nil
}

const (
	backfillBatch = 50
	// browsedPace spaces lookups of browsed titles, leaving most of a source's rate limit for everything else.
	browsedPace = 10 * time.Second
	idleWait    = time.Hour
	errorWait   = 10 * time.Minute
)

// Backfill looks up titles sources haven't matched yet, until ctx ends: the library first, then browsed titles slowly.
func (m *Manager) Backfill(ctx context.Context) {
	if n, err := m.q.BackfillMissingCoversFromMetadata(ctx); err != nil {
		log.Printf("cover backfill: %v", err)
	} else if n > 0 {
		log.Printf("cover backfill: filled %d media covers from metadata links", n)
	}
	var wg sync.WaitGroup
	for _, src := range m.sources {
		if src.Backfill && src.Lookup != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				m.backfill(ctx, src)
			}()
		}
	}
	wg.Wait()
}

func (m *Manager) backfill(ctx context.Context, src Source) {
	params := sqlcgen.ListMediaToBackfillParams{Covers: jsonList(src.Covers), Browsed: jsonList(src.Browsed), Provider: src.Key, Lim: backfillBatch}
	tidied := false
	matched := 0
	for {
		rows, err := m.q.ListMediaToBackfill(ctx, params)
		if err != nil {
			log.Printf("metadata backfill: %s: %v", src.Key, err)
			return
		}
		if len(rows) == 0 {
			if matched > 0 {
				log.Printf("metadata backfill: %s matched %d titles", src.Key, matched)
				matched = 0
			}
			if !tidied {
				m.recordMissingNames(ctx, src)
				m.refetchUntagged(ctx, src)
				tidied = true
			}
			if !sleep(ctx, idleWait) {
				return
			}
			continue
		}
		for _, r := range rows {
			if r.InLibrary == 0 && !sleep(ctx, browsedPace) {
				return
			}
			media, err := m.q.GetMedia(ctx, r.ID)
			if err != nil {
				continue
			}
			outcome, err := m.tryMatch(ctx, media, src)
			if err != nil {
				// A title that fails on its own is set aside, or the same one would come first again after the wait.
				if ctx.Err() == nil && !errors.Is(err, ErrRateLimited) {
					m.miss(ctx, media.ID, src)
				}
				if !sleep(ctx, errorWait) {
					return
				}
				break
			}
			if outcome == matchOutcomeMatched {
				matched++
			}
		}
	}
}

// sleep waits d, and reports false if ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func jsonList(kinds []ContentType) string {
	quoted := make([]string, len(kinds))
	for i, k := range kinds {
		quoted[i] = strconv.Quote(string(k))
	}
	return "[" + strings.Join(quoted, ",") + "]"
}

func (m *Manager) recordMissingNames(ctx context.Context, src Source) {
	links, err := m.q.ListMetadataLinksWithoutNames(ctx, src.Key)
	if err != nil || len(links) == 0 {
		return
	}
	log.Printf("metadata backfill: fetching %s names for %d matched titles", src.Key, len(links))
	for _, l := range links {
		if ctx.Err() != nil {
			return
		}
		cand, err := src.Lookup.Fetch(ctx, l.ProviderID)
		if err != nil {
			log.Printf("metadata backfill: names for media %d: %v", l.MediaID, err)
			if errors.Is(err, ErrRateLimited) {
				return
			}
			continue
		}
		if err := titles.SetMetadataNames(ctx, m.q, l.MediaID, src.Key, cand.Names); err != nil {
			log.Printf("metadata backfill: record names for media %d: %v", l.MediaID, err)
		}
	}
}

// refetchUntagged fetches matches made before tags were kept again.
func (m *Manager) refetchUntagged(ctx context.Context, src Source) {
	ids, err := m.q.ListMediaIDsWithoutProviderTags(ctx, src.Key)
	if err != nil || len(ids) == 0 {
		return
	}
	log.Printf("metadata backfill: fetching %s tags for %d titles matched without them", src.Key, len(ids))
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if _, err := m.refetch(ctx, id, src); err != nil {
			log.Printf("metadata backfill: refresh tags for media %d: %v", id, err)
			if errors.Is(err, ErrRateLimited) {
				return
			}
		}
	}
}

func (m *Manager) Search(ctx context.Context, key, query string, ct ContentType) ([]Candidate, error) {
	src, err := m.lookup(ctx, key)
	if err != nil {
		return nil, err
	}
	return src.Lookup.Search(ctx, query, ct)
}

// Apply matches a title by hand to an entry, which nothing automatic then replaces.
func (m *Manager) Apply(ctx context.Context, mediaID int64, key, providerID string) (sqlcgen.Medium, error) {
	src, err := m.lookup(ctx, key)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	cand, err := src.Lookup.Fetch(ctx, providerID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return m.applyCandidate(ctx, mediaID, *cand, 1, true)
}

// Refresh fetches the entry a title is matched to again.
func (m *Manager) Refresh(ctx context.Context, mediaID int64, key string) (sqlcgen.Medium, error) {
	src, err := m.lookup(ctx, key)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return m.refetch(ctx, mediaID, src)
}

// refetch fetches the entry a title is matched to again, keeping how sure and how fixed the match is.
func (m *Manager) refetch(ctx context.Context, mediaID int64, src Source) (sqlcgen.Medium, error) {
	link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: src.Key})
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("title %d has no %s match: %w", mediaID, src.Key, err)
	}
	cand, err := src.Lookup.Fetch(ctx, link.ProviderID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return m.applyCandidate(ctx, mediaID, *cand, link.Confidence, link.Locked != 0)
}

// Unlink drops a title's match with a source, and keeps it unmatched there until one is picked by hand.
func (m *Manager) Unlink(ctx context.Context, mediaID int64, key string) error {
	if _, err := m.Source(key); err != nil {
		return err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := m.q.WithTx(tx)
	if err := titles.RemoveMetadata(ctx, qtx, mediaID, key); err != nil {
		return err
	}
	if err := qtx.DismissMetadata(ctx, sqlcgen.DismissMetadataParams{MediaID: mediaID, Provider: key}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	go m.rerank(mediaID)
	return nil
}

// AllowAutomatic undoes an unlink and looks for a match right away; a source without lookups matches it on its next download.
func (m *Manager) AllowAutomatic(ctx context.Context, mediaID int64, key string) error {
	src, err := m.Source(key)
	if err != nil {
		return err
	}
	if err := m.q.UndismissMetadata(ctx, sqlcgen.UndismissMetadataParams{MediaID: mediaID, Provider: key}); err != nil {
		return err
	}
	switch {
	case !m.Enabled(ctx, src):
	case src.Lookup != nil:
		m.autoMatch(ctx, mediaID, src, false)
	case m.locals[key] != nil:
		for _, id := range m.locals[key].MatchTitles(ctx, []int64{mediaID}) {
			m.rerank(id)
		}
	}
	return nil
}

// Link is a title's AniList match, if it has one.
func (m *Manager) Link(ctx context.Context, mediaID int64) (*sqlcgen.MetadataLink, error) {
	link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: AniList})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &link, nil
}

// ProviderState is a title's standing with one source.
type ProviderState struct {
	Source Source
	Link   *sqlcgen.MetadataLink
	// Enabled is the source's switch; one that's off isn't contacted.
	Enabled   bool
	Dismissed bool
}

// Providers lists every source that covers the title's kind of work, with its match.
func (m *Manager) Providers(ctx context.Context, mediaID int64, ct ContentType) ([]ProviderState, error) {
	links, err := m.q.ListMetadataLinksByMedia(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	dismissed, err := m.q.ListDismissedMetadata(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	var out []ProviderState
	for _, src := range m.sources {
		if !src.covers(ct) {
			continue
		}
		st := ProviderState{Source: src, Enabled: m.Enabled(ctx, src), Dismissed: slices.Contains(dismissed, src.Key)}
		for i := range links {
			if links[i].Provider == src.Key {
				st.Link = &links[i]
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// mayAutoMatch reports whether a title has no match with a source and wasn't unlinked from it by hand.
func (m *Manager) mayAutoMatch(ctx context.Context, mediaID int64, key string) bool {
	if _, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: key}); err == nil {
		return false
	}
	dismissed, err := m.q.ListDismissedMetadata(ctx, mediaID)
	return err == nil && !slices.Contains(dismissed, key)
}

func (m *Manager) applyCandidate(ctx context.Context, mediaID int64, c Candidate, confidence float64, locked bool) (sqlcgen.Medium, error) {
	provider := c.Provider
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	defer tx.Rollback()
	qtx := m.q.WithTx(tx)
	if !locked {
		now, err := qtx.GetMetadataStanding(ctx, sqlcgen.GetMetadataStandingParams{MediaID: mediaID, Provider: provider})
		if err != nil {
			return sqlcgen.Medium{}, err
		}
		// An automatic match never replaces one picked by hand, or undoes an unlink made while it searched.
		if now.Dismissed || now.Locked != 0 {
			return m.q.GetMedia(ctx, mediaID)
		}
	}
	if err := WriteCandidate(ctx, qtx, mediaID, c, confidence, locked); err != nil {
		return sqlcgen.Medium{}, err
	}
	// A match picked by hand undoes an earlier unlink.
	if locked {
		if err := qtx.UndismissMetadata(ctx, sqlcgen.UndismissMetadataParams{MediaID: mediaID, Provider: provider}); err != nil {
			return sqlcgen.Medium{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return sqlcgen.Medium{}, err
	}
	go m.rerank(mediaID)
	return m.q.GetMedia(ctx, mediaID)
}

func (m *Manager) rerank(mediaID int64) {
	if err := m.recompute.RecomputeMedia(context.Background(), mediaID); err != nil {
		log.Printf("metadata: content filter rank for media %d: %v", mediaID, err)
	}
}

const pruneBatch = 200

// RecordOrder records the order the sources' details win in; titles can't be resolved before it.
func (m *Manager) RecordOrder(ctx context.Context) error {
	order := make([]string, len(m.sources))
	for i, s := range m.sources {
		order[i] = s.Key
	}
	return titles.SetProviderOrder(ctx, m.q, order)
}

// Prune drops what sources no longer on the server's list stored, and reports whether it dropped anything.
func (m *Manager) Prune(ctx context.Context) (bool, error) {
	stored, err := m.q.ListMetadataProviders(ctx)
	if err != nil {
		return false, err
	}
	pruned := false
	for _, p := range stored {
		if _, err := m.Source(p); err == nil {
			continue
		}
		if err := m.drop(ctx, p); err != nil {
			return pruned, fmt.Errorf("drop what %s stored: %w", p, err)
		}
		pruned = true
	}
	return pruned, nil
}

func (m *Manager) drop(ctx context.Context, provider string) error {
	ids, err := m.q.ListMediaWithProvider(ctx, provider)
	if err != nil {
		return err
	}
	for start := 0; start < len(ids); start += pruneBatch {
		if err := m.dropFrom(ctx, provider, ids[start:min(start+pruneBatch, len(ids))]); err != nil {
			return err
		}
	}
	if err := m.q.DeleteMetadataDismissals(ctx, provider); err != nil {
		return err
	}
	if err := m.q.DeleteMetadataMisses(ctx, provider); err != nil {
		return err
	}
	if err := m.q.DeleteSettingsUnder(ctx, SettingKey(provider, "")); err != nil {
		return err
	}
	log.Printf("metadata: %s is no longer a source; dropped what it stored for %d titles", provider, len(ids))
	return nil
}

func (m *Manager) dropFrom(ctx context.Context, provider string, ids []int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := m.q.WithTx(tx)
	for _, id := range ids {
		if err := titles.RemoveMetadata(ctx, qtx, id, provider); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// malCache expires so a relinked tracker or metadata match is picked up.
var malCache sync.Map // media id -> malEntry

type malEntry struct {
	id int
	at time.Time
}

const malCacheTTL = time.Hour

func rememberMal(mediaID int64, id int) {
	malCache.Store(mediaID, malEntry{id, time.Now()})
}

var malGroup singleflight.Group

// malWait caps how long a caller waits for a (possibly live, rate-limited) MAL lookup.
const malWait = 400 * time.Millisecond

func (m *Manager) MalID(ctx context.Context, mediaID int64) (int, error) {
	if v, ok := malCache.Load(mediaID); ok && time.Since(v.(malEntry).at) < malCacheTTL {
		return v.(malEntry).id, nil
	}

	key := strconv.FormatInt(mediaID, 10)
	done := make(chan struct{})
	var result int
	var resultErr error
	go func() {
		v, err, _ := malGroup.Do(key, func() (any, error) {
			return m.fetchMalID(context.Background(), mediaID)
		})
		if err == nil {
			result = v.(int)
		} else {
			resultErr = err
		}
		close(done)
	}()

	select {
	case <-done:
		return result, resultErr
	case <-time.After(malWait):
		return 0, nil
	}
}

// malFinder is a lookup that knows an entry's MyAnimeList id.
type malFinder interface {
	MalID(ctx context.Context, providerID string) (int, error)
}

func (m *Manager) fetchMalID(ctx context.Context, mediaID int64) (int, error) {
	var anilistID string
	if links, err := m.q.ListTrackerLinksByMedia(ctx, mediaID); err == nil {
		accts, _ := m.q.ListTrackerAccounts(ctx)
		typeByAcct := map[int64]string{}
		for _, a := range accts {
			typeByAcct[a.ID] = a.TrackerType
		}
		for _, l := range links {
			switch typeByAcct[l.TrackerAccountID] {
			case tracker.MALKey:
				if n, ok := tracker.MALID(l.ExternalTrackerID); ok {
					rememberMal(mediaID, n)
					return n, nil
				}
			case tracker.AniListKey:
				anilistID = l.ExternalTrackerID
			}
		}
	}

	if link, err := m.Link(ctx, mediaID); err == nil && link != nil {
		anilistID = link.ProviderID
	} else if err != nil {
		return 0, err
	}
	src, err := m.lookup(ctx, AniList)
	if err != nil || anilistID == "" {
		return 0, nil
	}
	finder, ok := src.Lookup.(malFinder)
	if !ok {
		return 0, nil
	}
	mal, err := finder.MalID(ctx, anilistID)
	if err != nil {
		return 0, err
	}
	rememberMal(mediaID, mal)
	return mal, nil
}

// RefreshAll fetches each match a title has again, and looks for the ones it lacks.
func (m *Manager) RefreshAll(ctx context.Context, mediaID int64, bulk bool) {
	for _, src := range m.sources {
		if src.Lookup == nil || !m.Enabled(ctx, src) {
			continue
		}
		// Refreshing many titles leaves a source's download to keep them current, and titles missed lately alone.
		if bulk && src.Download != nil {
			continue
		}
		_, err := m.refetch(ctx, mediaID, src)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			m.autoMatch(ctx, mediaID, src, bulk)
		case err != nil:
			log.Printf("metadata: refresh the %s match of media %d: %v", src.Key, mediaID, err)
		}
	}
}
