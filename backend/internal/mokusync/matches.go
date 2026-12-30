package mokusync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titles"
)

// KindTitleMatch is a title's metadata match with one provider, as decided by hand.
const KindTitleMatch = "title_match" // key: title key; field: provider; value a MatchChoice

// MatchChoice is an entry picked by hand, an unlink (None), or neither: matching is automatic.
type MatchChoice struct {
	ID   string `json:"id,omitempty"`
	None bool   `json:"none,omitempty"`
}

// Matcher fetches what a match decided on another device needs, once the write that brought it is committed.
type Matcher interface {
	MatchDecided(ctx context.Context, mediaID int64, provider string)
}

// SetMatcher fills in matches another device picked or set back to automatic.
func (e *Engine) SetMatcher(m Matcher) { e.matcher = m }

type decided struct {
	media    int64
	provider string
}

func readMatchChoice(ctx context.Context, q querier, mediaID int64, provider string) (MatchChoice, error) {
	var c MatchChoice
	err := q.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM metadata_dismissed WHERE media_id = ?1 AND provider = ?2),
		COALESCE((SELECT provider_id FROM metadata_links WHERE media_id = ?1 AND provider = ?2 AND locked = 1), '')`,
		mediaID, provider).Scan(&c.None, &c.ID)
	return c, err
}

func (e *Engine) captureTitleMatch(ctx context.Context, tx *sql.Tx, d dirtyRow, wall int64) (int, error) {
	mediaID, ok, err := resolveMedia(ctx, tx, d.key)
	if err != nil || !ok {
		return 0, err
	}
	c, err := readMatchChoice(ctx, tx, mediaID, d.field)
	if err != nil {
		return 0, err
	}
	return e.emitSet(ctx, tx, KindTitleMatch, d.key, d.field, mustJSON(c), wall)
}

// projectTitleMatch writes another device's decision; fetching a picked entry waits for the Matcher.
func (e *Engine) projectTitleMatch(ctx context.Context, tx *sql.Tx, t target) (bool, error) {
	mediaID, ok, err := resolveMedia(ctx, tx, t.key)
	if err != nil || !ok {
		return false, err
	}
	v, _, ok, err := register(ctx, tx, KindTitleMatch, t.key, t.field)
	if err != nil || !ok {
		return err == nil, err
	}
	var want MatchChoice
	if json.Unmarshal(v, &want) != nil {
		return true, nil
	}
	have, err := readMatchChoice(ctx, tx, mediaID, t.field)
	if err != nil || have == want {
		return err == nil, err
	}
	q := sqlcgen.New(tx)
	key := sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: t.field}
	switch {
	case want.None:
		if err := titles.RemoveMetadata(ctx, q, mediaID, t.field); err != nil {
			return false, err
		}
		err = q.DismissMetadata(ctx, sqlcgen.DismissMetadataParams{MediaID: mediaID, Provider: t.field})
	case want.ID != "":
		link, lerr := q.GetMetadataLink(ctx, key)
		switch {
		case lerr == nil && link.ProviderID == want.ID:
			_, err = tx.ExecContext(ctx, `UPDATE metadata_links SET locked = 1 WHERE id = ?`, link.ID)
		case lerr == nil || errors.Is(lerr, sql.ErrNoRows):
			if err = titles.RemoveMetadata(ctx, q, mediaID, t.field); err == nil {
				_, err = q.UpsertMetadataLink(ctx, sqlcgen.UpsertMetadataLinkParams{MediaID: mediaID, Provider: t.field, ProviderID: want.ID, Confidence: 1, Locked: 1})
			}
		default:
			err = lerr
		}
		if err == nil {
			err = q.UndismissMetadata(ctx, sqlcgen.UndismissMetadataParams{MediaID: mediaID, Provider: t.field})
		}
	default:
		if _, err = tx.ExecContext(ctx, `UPDATE metadata_links SET locked = 0 WHERE media_id = ? AND provider = ?`, mediaID, t.field); err == nil {
			err = q.UndismissMetadata(ctx, sqlcgen.UndismissMetadataParams{MediaID: mediaID, Provider: t.field})
		}
	}
	if err != nil {
		return false, err
	}
	e.decided = append(e.decided, decided{mediaID, t.field})
	return true, nil
}
