package titles

import (
	"context"
	"database/sql"
	"errors"

	"tsunagu/backend/internal/db/sqlcgen"
)

// What another device did to a title's sources, applied by Moku Sync inside the transaction it holds.

// MergeTx folds title from into title into, as Merge does. Another device already decided to merge
// them, so matches to different works don't stop it.
func MergeTx(ctx context.Context, db sqlcgen.DBTX, intoID, fromID int64) error {
	return merge(ctx, db, intoID, fromID, true)
}

// AttachIdentityTx adds a source to a title by its identity alone, as another device reported it. The
// source works once its extension is installed here; until then it waits, attached but unused.
func AttachIdentityTx(ctx context.Context, db sqlcgen.DBTX, mediaID int64, packageName, externalID string) (sqlcgen.MediaSource, error) {
	q := sqlcgen.New(db)
	existing, err := q.GetMediaSourceByIdentity(ctx, sqlcgen.GetMediaSourceByIdentityParams{PackageName: packageName, ExternalID: externalID})
	switch {
	case err == nil && existing.MediaID == mediaID:
		return existing, nil
	case err == nil:
		if err := MergeTx(ctx, db, mediaID, existing.MediaID); err != nil {
			return existing, err
		}
		return q.GetMediaSource(ctx, existing.ID)
	case !errors.Is(err, sql.ErrNoRows):
		return existing, err
	}
	var extID sql.NullInt64
	name := packageName
	if ext, err := q.GetExtensionByPackageName(ctx, packageName); err == nil {
		extID, name = sql.NullInt64{Int64: ext.ID, Valid: true}, ext.Name
	}
	next, err := q.NextMediaSourcePriority(ctx, mediaID)
	if err != nil {
		return sqlcgen.MediaSource{}, err
	}
	return q.CreateMediaSource(ctx, sqlcgen.CreateMediaSourceParams{
		MediaID: mediaID, Kind: "extension", ExtensionID: extID, ExtensionName: name,
		PackageName: packageName, ExternalID: externalID, Priority: next,
	})
}

// SplitTx splits a source off into a title of its own, as another device did. The new title takes the
// same key it has there (SplitKey).
func SplitTx(ctx context.Context, db sqlcgen.DBTX, sourceID int64) (sqlcgen.Medium, error) {
	return split(ctx, db, sourceID)
}

// DetachTx removes a source another device removed, unless it is the title's last source or has
// downloads here, which stay until removed on this device.
func DetachTx(ctx context.Context, db sqlcgen.DBTX, sourceID int64) (bool, error) {
	q := sqlcgen.New(db)
	src, err := q.GetMediaSource(ctx, sourceID)
	if err != nil {
		return false, err
	}
	sources, err := q.ListMediaSources(ctx, src.MediaID)
	if err != nil || len(sources) <= 1 {
		return false, err
	}
	downloaded, err := q.ListDownloadedChapterIDsBySource(ctx, sourceID)
	if err != nil || len(downloaded) > 0 {
		return false, err
	}
	if err := detach(ctx, db, sourceID); err != nil {
		return false, err
	}
	return true, setOrder(ctx, q, without(sources, sourceID))
}

// OrderTx puts a title's sources in the given order of identities; sources not named keep their
// relative order after the named ones.
func OrderTx(ctx context.Context, db sqlcgen.DBTX, mediaID int64, keys []string) error {
	q := sqlcgen.New(db)
	sources, err := q.ListMediaSources(ctx, mediaID)
	if err != nil {
		return err
	}
	byKey := map[string]int64{}
	for _, s := range sources {
		byKey[Key(s.PackageName, s.ExternalID)] = s.ID
	}
	var order []int64
	placed := map[int64]bool{}
	for _, k := range keys {
		if id, ok := byKey[k]; ok && !placed[id] {
			order = append(order, id)
			placed[id] = true
		}
	}
	for _, s := range sources {
		if !placed[s.ID] {
			order = append(order, s.ID)
		}
	}
	return setOrder(ctx, q, order)
}
