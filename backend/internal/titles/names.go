package titles

import (
	"context"
	"database/sql"
	"fmt"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titlematch"
)

// A title's names are kept in media_titles: one per source (what that source calls the entry) and the
// names its metadata match lists. A source's name goes with the source when it is split off or removed;
// metadata names go with the metadata link.

// Name origins.
const (
	OriginSource   = "source"
	OriginMetadata = "metadata"
)

// recordSourceName records what a source calls its entry, replacing what it called it before.
func recordSourceName(ctx context.Context, q *sqlcgen.Queries, src sqlcgen.MediaSource) error {
	id := sql.NullInt64{Int64: src.ID, Valid: true}
	if err := q.DeleteSourceTitleNames(ctx, id); err != nil {
		return fmt.Errorf("clear name of source %d: %w", src.ID, err)
	}
	return addName(ctx, q, src.MediaID, src.Title, sqlcgen.AddTitleNameParams{Origin: OriginSource, SourceID: id})
}

// SetMetadataNames replaces the names a title's match on a metadata provider lists.
func SetMetadataNames(ctx context.Context, q *sqlcgen.Queries, mediaID int64, provider string, names []titlematch.Name) error {
	if err := ClearMetadataNames(ctx, q, mediaID, provider); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n.Text] {
			continue
		}
		seen[n.Text] = true
		if err := addName(ctx, q, mediaID, n.Text, sqlcgen.AddTitleNameParams{Origin: OriginMetadata, Provider: provider, Kind: n.Kind}); err != nil {
			return err
		}
	}
	return nil
}

// ClearMetadataNames drops the names a title's match on a provider listed, for when the match goes.
func ClearMetadataNames(ctx context.Context, q *sqlcgen.Queries, mediaID int64, provider string) error {
	if err := q.DeleteMetadataTitleNames(ctx, sqlcgen.DeleteMetadataTitleNamesParams{MediaID: mediaID, Provider: provider}); err != nil {
		return fmt.Errorf("clear %s names of title %d: %w", provider, mediaID, err)
	}
	return nil
}

// addName adds one name with the origin fields of p; names that normalize to nothing aren't kept.
func addName(ctx context.Context, q *sqlcgen.Queries, mediaID int64, name string, p sqlcgen.AddTitleNameParams) error {
	normalized := titlematch.Normalize(name)
	if normalized == "" {
		return nil
	}
	p.MediaID, p.Name, p.Normalized = mediaID, name, normalized
	if err := q.AddTitleName(ctx, p); err != nil {
		return fmt.Errorf("add name of title %d: %w", mediaID, err)
	}
	return nil
}

// BackfillNames records the name of every source that has none recorded: all of them, the first time a
// server with names starts on an existing library. It does nothing once they are all recorded.
func BackfillNames(ctx context.Context, conn *sql.DB) (int, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	q := sqlcgen.New(tx)
	missing, err := q.ListSourcesWithoutNames(ctx)
	if err != nil {
		return 0, fmt.Errorf("list sources without names: %w", err)
	}
	for _, s := range missing {
		if err := addName(ctx, q, s.MediaID, s.Title, sqlcgen.AddTitleNameParams{
			Origin: OriginSource, SourceID: sql.NullInt64{Int64: s.ID, Valid: true},
		}); err != nil {
			return 0, err
		}
	}
	return len(missing), tx.Commit()
}
