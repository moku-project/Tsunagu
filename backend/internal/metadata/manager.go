package metadata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"tsunagu/backend/internal/anilistrl"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titlematch"
	"tsunagu/backend/internal/titles"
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

type Manager struct {
	db        *sql.DB
	q         *sqlcgen.Queries
	providers map[string]Provider
	settings  Settings
	recompute Recomputer
}

// Settings says whether titles may be matched to MangaBaka automatically; AniList always may.
type Settings struct {
	MangaBaka func() bool
}

func NewManager(db *sql.DB, q *sqlcgen.Queries, s Settings) *Manager {
	return &Manager{
		db: db,
		q:  q,
		providers: map[string]Provider{
			DefaultProvider:   NewAniList(),
			MangaBakaProvider: NewMangaBaka(),
		},
		settings: s,
	}
}

func (m *Manager) SetRecomputer(r Recomputer) { m.recompute = r }

const DefaultProvider = "anilist"

// AutoEnrich matches a title wherever it may be matched automatically, AniList first so MangaBaka can follow its match.
func (m *Manager) AutoEnrich(ctx context.Context, mediaID int64) error {
	m.autoMatch(ctx, mediaID, DefaultProvider)
	if m.settings.MangaBaka() {
		m.autoMatch(ctx, mediaID, MangaBakaProvider)
	}
	return nil
}

func (m *Manager) autoMatch(ctx context.Context, mediaID int64, provider string) {
	media, err := m.q.GetMedia(ctx, mediaID)
	if err != nil || !m.mayAutoMatch(ctx, mediaID, provider) {
		return
	}
	if provider == MangaBakaProvider && contentTypeOf(media) == Anime {
		return
	}
	if outcome, _ := m.tryMatch(ctx, media, provider); outcome == matchOutcomeNoMatch && provider == DefaultProvider {
		_ = m.q.SetMediaMetadataSearchFailed(ctx, mediaID)
	}
}

func (m *Manager) tryMatch(ctx context.Context, media sqlcgen.Medium, provider string) (matchOutcome, error) {
	best, score, err := m.findMatch(ctx, media, provider)
	if err != nil {
		log.Printf("metadata: auto search %s for %q: %v", provider, media.Title, err)
		return matchOutcomeError, err
	}
	if score < AutoApplyScore {
		log.Printf("metadata: no confident %s match for %q (best %.2f)", provider, media.Title, score)
		return matchOutcomeNoMatch, nil
	}
	if provider == MangaBakaProvider {
		// MangaBaka's search leaves tags out, so the match is fetched whole.
		full, err := m.providers[provider].Fetch(ctx, best.ProviderID)
		if err != nil {
			log.Printf("metadata: fetch %s match for media %d: %v", provider, media.ID, err)
			return matchOutcomeError, err
		}
		best = *full
	}
	if _, err := m.applyCandidate(ctx, media.ID, best, score, false); err != nil {
		log.Printf("metadata: apply auto %s match for media %d: %v", provider, media.ID, err)
		return matchOutcomeError, err
	}
	return matchOutcomeMatched, nil
}

const maxSearches = 3

// findMatch searches a provider by the title's names; an entry tied to the title's AniList match wins outright.
func (m *Manager) findMatch(ctx context.Context, media sqlcgen.Medium, provider string) (Candidate, float64, error) {
	names := []string{media.Title}
	if rows, err := m.q.ListTitleNames(ctx, media.ID); err == nil {
		for _, r := range rows {
			if r.Origin == titles.OriginSource {
				names = append(names, r.Name)
			}
		}
	}
	aniList := ""
	if provider != DefaultProvider {
		if l, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: media.ID, Provider: DefaultProvider}); err == nil {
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
		cands, err := m.providers[provider].Search(ctx, name, contentTypeOf(media))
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

func (m *Manager) EnrichLibrary(ctx context.Context) {
	if n, err := m.q.BackfillMissingCoversFromMetadata(ctx); err != nil {
		log.Printf("cover backfill: %v", err)
	} else if n > 0 {
		log.Printf("cover backfill: filled %d media covers from metadata links", n)
	}

	ids, err := m.q.ListMediaIDsWithoutMetadataLink(ctx)
	if err != nil {
		log.Printf("metadata backfill: %v", err)
		return
	}
	if len(ids) == 0 {
		m.recordMissingNames(ctx)
		return
	}
	log.Printf("metadata backfill: %d unmatched media, working through them (~%dm)",
		len(ids), len(ids)*1500/60000+1)
	matched := 0
	for i, id := range ids {
		if ctx.Err() != nil {
			return
		}
		media, err := m.q.GetMedia(ctx, id)
		if err != nil {
			continue
		}
		outcome, err := m.tryMatch(ctx, media, DefaultProvider)
		switch outcome {
		case matchOutcomeMatched:
			matched++
		case matchOutcomeNoMatch:
			_ = m.q.SetMediaMetadataSearchFailed(ctx, id)
		}
		if errors.Is(err, anilistrl.ErrRateLimited) {
			log.Printf("metadata backfill: anilist rate-limited, paused after %d/%d (%d matched)", i+1, len(ids), matched)
			return
		}
		if (i+1)%50 == 0 {
			log.Printf("metadata backfill: %d/%d checked, %d matched", i+1, len(ids), matched)
		}
	}
	log.Printf("metadata backfill: done -- matched %d/%d", matched, len(ids))
	m.refreshSparseTags(ctx)
	m.recordMissingNames(ctx)
}

func (m *Manager) recordMissingNames(ctx context.Context) {
	links, err := m.q.ListMetadataLinksWithoutNames(ctx, DefaultProvider)
	if err != nil || len(links) == 0 {
		return
	}
	log.Printf("metadata backfill: fetching names for %d matched media", len(links))
	for _, l := range links {
		if ctx.Err() != nil {
			return
		}
		cand, err := m.providers[DefaultProvider].Fetch(ctx, l.ProviderID)
		if err != nil {
			log.Printf("metadata backfill: names for media %d: %v", l.MediaID, err)
			if errors.Is(err, anilistrl.ErrRateLimited) {
				return
			}
			continue
		}
		if err := titles.SetMetadataNames(ctx, m.q, l.MediaID, DefaultProvider, cand.Names); err != nil {
			log.Printf("metadata backfill: record names for media %d: %v", l.MediaID, err)
		}
	}
}

func (m *Manager) refreshSparseTags(ctx context.Context) {
	ids, err := m.q.ListMediaIDsWithSparseTags(ctx, 5)
	if err != nil || len(ids) == 0 {
		return
	}
	log.Printf("metadata backfill: %d linked media with sparse tags, refreshing", len(ids))
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if _, err := m.refetch(ctx, id, DefaultProvider); err != nil {
			log.Printf("metadata backfill: refresh tags for media %d: %v", id, err)
			if errors.Is(err, anilistrl.ErrRateLimited) {
				log.Printf("metadata backfill: anilist rate-limited during sparse-tag refresh, stopping")
				return
			}
		}
	}
}

func (m *Manager) Search(ctx context.Context, provider, query string, ct ContentType) ([]Candidate, error) {
	p, ok := m.providers[provider]
	if !ok {
		return nil, fmt.Errorf("unknown metadata provider %q", provider)
	}
	return p.Search(ctx, query, ct)
}

func (m *Manager) Apply(ctx context.Context, mediaID int64, provider, providerID string) (sqlcgen.Medium, error) {
	p, ok := m.providers[provider]
	if !ok {
		return sqlcgen.Medium{}, fmt.Errorf("unknown metadata provider %q", provider)
	}
	cand, err := p.Fetch(ctx, providerID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return m.applyCandidate(ctx, mediaID, *cand, 1, true)
}

// Refresh fetches a title's match with a provider again. An automatic AniList match is looked for afresh.
func (m *Manager) Refresh(ctx context.Context, mediaID int64, provider string) (sqlcgen.Medium, error) {
	if provider != DefaultProvider {
		return m.refetch(ctx, mediaID, provider)
	}
	media, err := m.q.GetMedia(ctx, mediaID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: DefaultProvider})
	switch {
	case err == nil && link.Locked != 0:
		return m.Apply(ctx, mediaID, link.Provider, link.ProviderID)
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return sqlcgen.Medium{}, err
	}
	if err != nil && !m.mayAutoMatch(ctx, mediaID, DefaultProvider) {
		return media, nil
	}
	best, score, err := m.findMatch(ctx, media, DefaultProvider)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	if score < AutoApplyScore {
		return media, nil
	}
	return m.applyCandidate(ctx, mediaID, best, score, false)
}

// Unlink drops a title's match with a provider, and keeps it unmatched there until one is picked by hand.
func (m *Manager) Unlink(ctx context.Context, mediaID int64, provider string) error {
	if err := m.known(provider); err != nil {
		return err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := m.q.WithTx(tx)
	if err := RemoveProvider(ctx, qtx, mediaID, provider); err != nil {
		return err
	}
	if err := qtx.DismissMetadata(ctx, sqlcgen.DismissMetadataParams{MediaID: mediaID, Provider: provider}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if m.recompute != nil {
		go func() { _ = m.recompute.RecomputeMedia(context.Background(), mediaID) }()
	}
	return nil
}

func (m *Manager) Link(ctx context.Context, mediaID int64) (*sqlcgen.MetadataLink, error) {
	link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: DefaultProvider})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &link, nil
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

func (m *Manager) fetchMalID(ctx context.Context, mediaID int64) (int, error) {
	al, _ := m.providers[DefaultProvider].(*AniList)

	var anilistID string
	if links, err := m.q.ListTrackerLinksByMedia(ctx, mediaID); err == nil {
		accts, _ := m.q.ListTrackerAccounts(ctx)
		typeByAcct := map[int64]string{}
		for _, a := range accts {
			typeByAcct[a.ID] = a.TrackerType
		}
		for _, l := range links {
			switch typeByAcct[l.TrackerAccountID] {
			case "mal":
				id := l.ExternalTrackerID
				if i := strings.IndexByte(id, ':'); i >= 0 {
					id = id[i+1:]
				}
				if n, err := strconv.Atoi(id); err == nil && n > 0 {
					rememberMal(mediaID, n)
					return n, nil
				}
			case "anilist":
				anilistID = l.ExternalTrackerID
			}
		}
	}

	if link, err := m.Link(ctx, mediaID); err == nil && link != nil {
		anilistID = link.ProviderID
	} else if err != nil {
		return 0, err
	}

	if anilistID == "" || al == nil {
		return 0, nil
	}
	mal, err := al.MalID(ctx, anilistID)
	if err != nil {
		return 0, err
	}
	rememberMal(mediaID, mal)
	return mal, nil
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
	if m.recompute != nil {
		go func() { _ = m.recompute.RecomputeMedia(context.Background(), mediaID) }()
	}
	return m.q.GetMedia(ctx, mediaID)
}

// WriteCandidate stores a provider's match for a title and resolves the title again.
func WriteCandidate(ctx context.Context, qtx *sqlcgen.Queries, mediaID int64, c Candidate, confidence float64, locked bool) error {
	provider := c.Provider
	if old, err := qtx.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: provider}); err == nil && old.CoverUrl != c.CoverURL {
		if err := qtx.ClearFilledMediaCover(ctx, sqlcgen.ClearFilledMediaCoverParams{ID: mediaID, CoverPath: old.CoverUrl}); err != nil {
			return err
		}
	}
	if err := qtx.UpsertMetadataRecord(ctx, sqlcgen.UpsertMetadataRecordParams{
		MediaID:     mediaID,
		Provider:    provider,
		Description: nullString(c.Description),
		Status:      nullString(c.Status),
		Authors:     nullString(strings.Join(c.Authors, ", ")),
		CoverUrl:    nullString(c.CoverURL),
		StartYear:   sql.NullInt64{Int64: int64(c.StartYear), Valid: c.StartYear > 0},
		IsAdult:     c.IsAdult,
	}); err != nil {
		return fmt.Errorf("record %s for media %d: %w", provider, mediaID, err)
	}
	if err := setProviderTags(ctx, qtx, mediaID, provider, c); err != nil {
		return err
	}
	if err := qtx.GapFillMediaCover(ctx, sqlcgen.GapFillMediaCoverParams{CoverPath: c.CoverURL, ID: mediaID}); err != nil {
		return fmt.Errorf("fill cover of media %d: %w", mediaID, err)
	}

	if _, err := qtx.UpsertMetadataLink(ctx, sqlcgen.UpsertMetadataLinkParams{
		MediaID:     mediaID,
		Provider:    provider,
		ProviderID:  c.ProviderID,
		ProviderUrl: c.URL,
		CoverUrl:    c.CoverURL,
		Confidence:  confidence,
		Locked:      b2i(locked),
		Title:       c.PrimaryTitle,
	}); err != nil {
		return err
	}
	if err := titles.SetMetadataNames(ctx, qtx, mediaID, provider, c.Names); err != nil {
		return err
	}
	return titles.Resolve(ctx, qtx, mediaID)
}

// RemoveProvider drops a provider's match for a title and resolves the title again.
func RemoveProvider(ctx context.Context, qtx *sqlcgen.Queries, mediaID int64, provider string) error {
	switch old, err := qtx.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: provider}); {
	case err == nil:
		if err := refillCover(ctx, qtx, mediaID, provider, old.CoverUrl); err != nil {
			return err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if err := qtx.DeleteMetadataLink(ctx, sqlcgen.DeleteMetadataLinkParams{MediaID: mediaID, Provider: provider}); err != nil {
		return err
	}
	if err := titles.ClearMetadataNames(ctx, qtx, mediaID, provider); err != nil {
		return err
	}
	if err := qtx.DeleteMetadataRecord(ctx, sqlcgen.DeleteMetadataRecordParams{MediaID: mediaID, Provider: provider}); err != nil {
		return err
	}
	if err := qtx.ClearMetadataTags(ctx, sqlcgen.ClearMetadataTagsParams{MediaID: mediaID, Provider: provider}); err != nil {
		return err
	}
	return titles.Resolve(ctx, qtx, mediaID)
}

// setProviderTags replaces the genres and tags a provider lists for a title.
func setProviderTags(ctx context.Context, q *sqlcgen.Queries, mediaID int64, provider string, c Candidate) error {
	if err := q.ClearMetadataTags(ctx, sqlcgen.ClearMetadataTagsParams{MediaID: mediaID, Provider: provider}); err != nil {
		return fmt.Errorf("clear %s tags of media %d: %w", provider, mediaID, err)
	}
	add := func(name, role string, weight int, spoiler bool) error {
		if name == "" {
			return nil
		}
		if err := q.AddMetadataTag(ctx, sqlcgen.AddMetadataTagParams{
			MediaID: mediaID, Provider: provider, Name: name, Role: role, Weight: int64(weight), Spoiler: spoiler,
		}); err != nil {
			return fmt.Errorf("add %s %q to media %d: %w", role, name, mediaID, err)
		}
		return nil
	}
	for _, g := range c.Genres {
		if err := add(g, titles.RoleGenre, 0, false); err != nil {
			return err
		}
	}
	for _, t := range c.Tags {
		if err := add(t.Name, titles.RoleTag, t.Weight, t.Spoiler); err != nil {
			return err
		}
	}
	return nil
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func contentTypeOf(media sqlcgen.Medium) ContentType {
	switch media.ContentType {
	case "anime":
		return Anime
	case "novel":
		return Novel
	default:
		return Manga
	}
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// refetch fetches the entry a title is matched to again, keeping how sure and how fixed the match is.
func (m *Manager) refetch(ctx context.Context, mediaID int64, provider string) (sqlcgen.Medium, error) {
	p, ok := m.providers[provider]
	if !ok {
		return sqlcgen.Medium{}, fmt.Errorf("unknown metadata provider %q", provider)
	}
	link, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: provider})
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("title %d has no %s match: %w", mediaID, provider, err)
	}
	cand, err := p.Fetch(ctx, link.ProviderID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	return m.applyCandidate(ctx, mediaID, *cand, link.Confidence, link.Locked != 0)
}

// AllowAutomatic undoes an unlink and looks for a match with that provider right away.
func (m *Manager) AllowAutomatic(ctx context.Context, mediaID int64, provider string) error {
	if err := m.known(provider); err != nil {
		return err
	}
	if err := m.q.UndismissMetadata(ctx, sqlcgen.UndismissMetadataParams{MediaID: mediaID, Provider: provider}); err != nil {
		return err
	}
	m.autoMatch(ctx, mediaID, provider)
	return nil
}

func (m *Manager) known(provider string) error {
	if _, ok := m.providers[provider]; !ok {
		return fmt.Errorf("unknown metadata provider %q", provider)
	}
	return nil
}

// ProviderState is a title's standing with one provider.
type ProviderState struct {
	Provider  string
	Link      *sqlcgen.MetadataLink
	Dismissed bool
}

// Providers lists every provider that covers the title's kind of work, with its match.
func (m *Manager) Providers(ctx context.Context, mediaID int64, ct ContentType) ([]ProviderState, error) {
	links, err := m.q.ListMetadataLinksByMedia(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	dismissed, err := m.q.ListDismissedMetadata(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	names := []string{DefaultProvider}
	if ct != Anime {
		names = append(names, MangaBakaProvider)
	}
	out := make([]ProviderState, 0, len(names))
	for _, p := range names {
		st := ProviderState{Provider: p, Dismissed: slices.Contains(dismissed, p)}
		for i := range links {
			if links[i].Provider == p {
				st.Link = &links[i]
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// mayAutoMatch reports whether a title has no match with a provider and wasn't unlinked from it by hand.
func (m *Manager) mayAutoMatch(ctx context.Context, mediaID int64, provider string) bool {
	if _, err := m.q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: provider}); err == nil {
		return false
	}
	dismissed, err := m.q.ListDismissedMetadata(ctx, mediaID)
	return err == nil && !slices.Contains(dismissed, provider)
}

// refillCover takes back the cover a provider filled in for a title, and fills in another provider's instead.
func refillCover(ctx context.Context, qtx *sqlcgen.Queries, mediaID int64, provider, cover string) error {
	if err := qtx.ClearFilledMediaCover(ctx, sqlcgen.ClearFilledMediaCoverParams{ID: mediaID, CoverPath: cover}); err != nil {
		return err
	}
	links, err := qtx.ListMetadataLinksByMedia(ctx, mediaID)
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.Provider != provider && l.CoverUrl != "" {
			return qtx.GapFillMediaCover(ctx, sqlcgen.GapFillMediaCoverParams{CoverPath: l.CoverUrl, ID: mediaID})
		}
	}
	return nil
}
