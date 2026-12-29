package titles

import (
	"context"
	"database/sql"
	"errors"

	"tsunagu/backend/internal/db/sqlcgen"
)

// RemoveMetadata drops a provider's match for a title, with the cover it filled in, and resolves the title again.
func RemoveMetadata(ctx context.Context, q *sqlcgen.Queries, mediaID int64, provider string) error {
	switch old, err := q.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: provider}); {
	case err == nil:
		if err := refillCover(ctx, q, mediaID, provider, old.CoverUrl); err != nil {
			return err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if err := q.DeleteMetadataLink(ctx, sqlcgen.DeleteMetadataLinkParams{MediaID: mediaID, Provider: provider}); err != nil {
		return err
	}
	if err := ClearMetadataNames(ctx, q, mediaID, provider); err != nil {
		return err
	}
	if err := q.DeleteMetadataRecord(ctx, sqlcgen.DeleteMetadataRecordParams{MediaID: mediaID, Provider: provider}); err != nil {
		return err
	}
	if err := q.ClearMetadataTags(ctx, sqlcgen.ClearMetadataTagsParams{MediaID: mediaID, Provider: provider}); err != nil {
		return err
	}
	return Resolve(ctx, q, mediaID)
}

// refillCover takes back the cover a provider filled in for a title, and fills in another provider's instead.
func refillCover(ctx context.Context, q *sqlcgen.Queries, mediaID int64, provider, cover string) error {
	if err := q.ClearFilledMediaCover(ctx, sqlcgen.ClearFilledMediaCoverParams{ID: mediaID, CoverPath: cover}); err != nil {
		return err
	}
	links, err := q.ListMetadataLinksByMedia(ctx, mediaID)
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.Provider != provider && l.CoverUrl != "" {
			return q.GapFillMediaCover(ctx, sqlcgen.GapFillMediaCoverParams{CoverPath: l.CoverUrl, ID: mediaID})
		}
	}
	return nil
}
