package metadata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titles"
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
	lookups   chan int64
	pendingMu sync.Mutex
	pending   map[int64]bool
}

func NewManager(db *sql.DB, q *sqlcgen.Queries, sources []Source, r Recomputer) *Manager {
	return &Manager{db: db, q: q, sources: sources, recompute: r, locals: map[string]Local{}, stored: make(chan struct{}, 1), lookups: make(chan int64, lookupQueue), pending: map[int64]bool{}}
}

// UseLocal tries a source's kept database before looking titles up online; call it before matching starts.
func (m *Manager) UseLocal(key string, l Local) { m.locals[key] = l }

// SettingKey is where a source keeps one of its settings.
func SettingKey(source, name string) string { return "source." + source + "." + name }

func (m *Manager) Sources() []Source { return m.sources }

// First picks the link on the earliest source in order, or nil.
func (m *Manager) First(links []sqlcgen.MetadataLink) *sqlcgen.MetadataLink {
	for _, src := range m.sources {
		for i := range links {
			if links[i].Provider == src.Key {
				return &links[i]
			}
		}
	}
	return nil
}

func (m *Manager) Source(key string) (Source, error) {
	for _, s := range m.sources {
		if s.Key == key {
			return s, nil
		}
	}
	return Source{}, fmt.Errorf("unknown metadata source %q", key)
}

// lookup gives a source that is on and can look up single titles.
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
	m.matchNow(ctx, mediaID, src)
	return nil
}

func (m *Manager) matchNow(ctx context.Context, mediaID int64, src Source) {
	switch {
	case !m.Enabled(ctx, src):
	case src.Lookup != nil:
		m.autoMatch(ctx, mediaID, src, false)
	case m.locals[src.Key] != nil:
		for _, id := range m.locals[src.Key].MatchTitles(ctx, []int64{mediaID}) {
			m.rerank(id)
		}
	}
}

// MatchDecided fills in a match another device decided: the entry it picked, or an automatic one once it allowed that again.
func (m *Manager) MatchDecided(ctx context.Context, mediaID int64, key string) {
	src, err := m.Source(key)
	if err != nil {
		return
	}
	go func() {
		now, err := m.q.GetMetadataStanding(ctx, sqlcgen.GetMetadataStandingParams{MediaID: mediaID, Provider: key})
		if err != nil {
			return
		}
		switch {
		// A source without lookups fills a picked entry in on its next download; one switched off isn't contacted.
		case now.Locked != 0 && src.Lookup != nil && m.Enabled(ctx, src):
			if _, err := m.refetch(ctx, mediaID, src); err != nil {
				log.Printf("metadata: fetch the %s entry another device picked for media %d: %v", key, mediaID, err)
			}
		case now.Dismissed || now.Locked != 0:
		case now.ProviderID == "":
			m.matchNow(ctx, mediaID, src)
		}
		m.rerank(mediaID)
	}()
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

func (m *Manager) rerank(mediaID int64) {
	if err := m.recompute.RecomputeMedia(context.Background(), mediaID); err != nil {
		log.Printf("metadata: content filter rank for media %d: %v", mediaID, err)
	}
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
