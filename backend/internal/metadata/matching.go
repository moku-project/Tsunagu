package metadata

import (
	"context"
	"log"
	"slices"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titlematch"
	"tsunagu/backend/internal/titles"
)

// AutoEnrich looks a title up on every source that may match it automatically, in order, so later ones can follow its AniList match.
func (m *Manager) AutoEnrich(ctx context.Context, mediaID int64) {
	for _, src := range m.sources {
		if src.Lookup != nil && m.Enabled(ctx, src) {
			m.autoMatch(ctx, mediaID, src, true)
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
func (m *Manager) tryMatch(ctx context.Context, media sqlcgen.Medium, src Source) (bool, error) {
	best, score, err := m.findMatch(ctx, media, src)
	if err != nil {
		log.Printf("metadata: search %s for %q: %v", src.Key, media.Title, err)
		return false, err
	}
	if score < AutoApplyScore {
		m.miss(ctx, media.ID, src)
		return false, nil
	}
	if src.PartialSearch {
		full, err := src.Lookup.Fetch(ctx, best.ProviderID)
		if err != nil {
			log.Printf("metadata: fetch %s match for media %d: %v", src.Key, media.ID, err)
			return false, err
		}
		best = *full
	}
	if _, err := m.applyCandidate(ctx, media.ID, best, score, false); err != nil {
		log.Printf("metadata: store %s match for media %d: %v", src.Key, media.ID, err)
		m.miss(ctx, media.ID, src)
		return false, nil
	}
	return true, nil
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
		if id, err := m.q.TiedAniListID(ctx, sqlcgen.TiedAniListIDParams{MediaID: media.ID, Anilist: AniList}); err == nil && id != "" {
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
