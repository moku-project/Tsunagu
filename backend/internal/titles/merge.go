package titles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"tsunagu/backend/internal/db/sqlcgen"
)

// merge folds title from into title into; Store.Merge and MergeTx run it in a transaction.
func merge(ctx context.Context, tx sqlcgen.DBTX, intoID, fromID int64, force bool) error {
	q := sqlcgen.New(tx)
	if intoID == fromID {
		return ErrSameTitle
	}
	into, err := q.GetMedia(ctx, intoID)
	if err != nil {
		return fmt.Errorf("title %d: %w", intoID, ErrNotFound)
	}
	from, err := q.GetMedia(ctx, fromID)
	if err != nil {
		return fmt.Errorf("title %d: %w", fromID, ErrNotFound)
	}
	if into.ContentType != from.ContentType {
		return ErrKindMismatch
	}
	if !force {
		c, err := q.MetadataConflict(ctx, sqlcgen.MetadataConflictParams{MediaID: intoID, MediaID_2: fromID})
		if err == nil {
			return fmt.Errorf("%w (%s %s and %s)", ErrDifferentWorks, c.Provider, c.AID, c.BID)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("compare metadata: %w", err)
		}
	}
	sources, err := q.ListMediaSources(ctx, fromID)
	if err != nil {
		return err
	}
	next, err := q.NextMediaSourcePriority(ctx, intoID)
	if err != nil {
		return err
	}
	exec := func(what, query string, args ...any) error {
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("merge %s: %w", what, err)
		}
		return nil
	}
	// The merged title's progress rows are all on its own chapters, so they move as they are.
	if err := exec("progress", `UPDATE reading_progress SET media_id = ? WHERE media_id = ?`, intoID, fromID); err != nil {
		return err
	}
	for i, src := range sources {
		if err := q.MoveSourceChapters(ctx, sqlcgen.MoveSourceChaptersParams{ToMediaID: intoID, SourceID: src.ID}); err != nil {
			return fmt.Errorf("move chapters: %w", err)
		}
		if err := q.MoveMediaSource(ctx, sqlcgen.MoveMediaSourceParams{ToMediaID: intoID, Priority: next + int64(i), ID: src.ID}); err != nil {
			return fmt.Errorf("move source: %w", err)
		}
	}
	steps := []struct{ what, query string }{
		{"folders", `INSERT OR IGNORE INTO media_folders (media_id, folder_id) SELECT ?, folder_id FROM media_folders WHERE media_id = ?`},
		// A provider's record and tags go with its match, so they move only where into has no match of its own.
		{"metadata records", `UPDATE metadata_records SET media_id = ?1 WHERE media_id = ?2
			AND provider NOT IN (SELECT provider FROM metadata_links WHERE media_id = ?1)`},
		{"metadata tags", `UPDATE metadata_tags SET media_id = ?1 WHERE media_id = ?2
			AND provider NOT IN (SELECT provider FROM metadata_links WHERE media_id = ?1)`},
		{"metadata names", `DELETE FROM media_titles WHERE media_id = ?2 AND origin = 'metadata'
			AND provider IN (SELECT provider FROM metadata_links WHERE media_id = ?1)`},
		{"names", `UPDATE media_titles SET media_id = ?1 WHERE media_id = ?2`},
		// Where both have one, into's link to a tracker, metadata match or automation rules wins.
		{"trackers", `UPDATE OR IGNORE tracker_links SET media_id = ? WHERE media_id = ?`},
		{"metadata", `UPDATE OR IGNORE metadata_links SET media_id = ? WHERE media_id = ?`},
		{"dismissed metadata", `UPDATE OR IGNORE metadata_dismissed SET media_id = ? WHERE media_id = ?`},
		{"automation", `UPDATE OR IGNORE media_automation SET media_id = ? WHERE media_id = ?`},
		{"history", `UPDATE reading_sessions SET media_id = ? WHERE media_id = ?`},
	}
	for _, st := range steps {
		if err := exec(st.what, st.query, intoID, fromID); err != nil {
			return err
		}
	}
	// A match picked by hand outweighs an unlink, and an unlink outweighs an automatic match.
	const unlinkedAuto = `SELECT l.provider FROM metadata_links l
		JOIN metadata_dismissed d ON d.media_id = l.media_id AND d.provider = l.provider
		WHERE l.media_id = ?1 AND l.locked = 0`
	for _, st := range []struct{ what, query string }{
		{"unlinks", `DELETE FROM metadata_dismissed WHERE media_id = ?1
			AND provider IN (SELECT provider FROM metadata_links WHERE media_id = ?1 AND locked = 1)`},
		{"unlinked records", `DELETE FROM metadata_records WHERE media_id = ?1 AND provider IN (` + unlinkedAuto + `)`},
		{"unlinked tags", `DELETE FROM metadata_tags WHERE media_id = ?1 AND provider IN (` + unlinkedAuto + `)`},
		{"unlinked names", `DELETE FROM media_titles WHERE media_id = ?1 AND origin = 'metadata' AND provider IN (` + unlinkedAuto + `)`},
		{"unlinked matches", `DELETE FROM metadata_links WHERE media_id = ?1 AND provider IN (` + unlinkedAuto + `)`},
	} {
		if err := exec(st.what, st.query, intoID); err != nil {
			return err
		}
	}
	// In the library if either was, since the earlier of the two dates; last viewed is the later.
	if err := exec("library state", `UPDATE media SET
			added_at = CASE
				WHEN added_at IS NULL THEN (SELECT f.added_at FROM media f WHERE f.id = ?1)
				WHEN (SELECT f.added_at FROM media f WHERE f.id = ?1) IS NULL THEN added_at
				ELSE MIN(added_at, (SELECT f.added_at FROM media f WHERE f.id = ?1)) END,
			last_viewed_at = CASE
				WHEN last_viewed_at IS NULL THEN (SELECT f.last_viewed_at FROM media f WHERE f.id = ?1)
				WHEN (SELECT f.last_viewed_at FROM media f WHERE f.id = ?1) IS NULL THEN last_viewed_at
				ELSE MAX(last_viewed_at, (SELECT f.last_viewed_at FROM media f WHERE f.id = ?1)) END
		WHERE id = ?2`, fromID, intoID); err != nil {
		return err
	}
	// Other devices may still send changes under the merged title's key.
	if from.SyncKey.Valid {
		if err := q.AddMediaSyncAlias(ctx, sqlcgen.AddMediaSyncAliasParams{Key: from.SyncKey.String, MediaID: intoID}); err != nil {
			return err
		}
	}
	if err := q.MoveMediaSyncAliases(ctx, sqlcgen.MoveMediaSyncAliasesParams{ToMediaID: intoID, FromMediaID: fromID}); err != nil {
		return err
	}
	if err := q.DeleteMedia(ctx, fromID); err != nil {
		return fmt.Errorf("delete merged title: %w", err)
	}
	if err := Resolve(ctx, q, intoID); err != nil {
		return err
	}
	if from.SyncKey.Valid {
		// Deleting the merged title queued a library removal under its key; it was merged, not removed.
		if err := exec("sync queue", `DELETE FROM sync_dirty WHERE kind = 'library' AND field = ?`, from.SyncKey.String); err != nil {
			return err
		}
	}
	return nil
}
