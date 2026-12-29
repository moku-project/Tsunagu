// Package titles keeps titles and their ordered sources; the first source is the active one.
package titles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"tsunagu/backend/internal/db/sqlcgen"
)

// Listing is what a source says about one of its entries.
type Listing struct {
	Extension   sqlcgen.Extension
	ExternalID  string
	Title       string
	CoverURL    string
	Description string
	Status      string
	Author      string
	Artist      string
	// Genres the source lists; a details call's replace a search's.
	Genres []string
	// WithDetails is set when the listing came from the source's details call rather than a search.
	WithDetails bool
}

// Key is how Moku Sync names a source's entry: the same format it has always used for titles.
func Key(packageName, externalID string) string {
	return packageName + "\x1f" + externalID
}

var (
	ErrNotFound     = errors.New("not found")
	ErrLastSource   = errors.New("a title needs at least one source; delete the title instead")
	ErrWrongSources = errors.New("the order must list each of the title's sources exactly once")
	ErrSameTitle    = errors.New("a title can't be merged into itself")
	ErrKindMismatch = errors.New("titles of different content types can't share sources")
	// ErrDifferentWorks refuses to merge titles matched to different metadata entries, unless forced.
	ErrDifferentWorks = errors.New("these titles are matched to different works")
)

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// ForSource finds or makes the title for a source's entry and records what the listing says about it.
func ForSource(ctx context.Context, q *sqlcgen.Queries, l Listing) (sqlcgen.Medium, sqlcgen.MediaSource, error) {
	m, src, err := forSource(ctx, q, l)
	if err != nil || !l.WithDetails {
		return m, src, err
	}
	if len(l.Genres) > 0 {
		if err := SetSourceGenres(ctx, q, src.ID, l.Genres); err != nil {
			return m, src, err
		}
	}
	if src.Priority != 0 {
		return m, src, nil
	}
	if err := Resolve(ctx, q, src.MediaID); err != nil {
		return m, src, err
	}
	m, err = q.GetMedia(ctx, src.MediaID)
	return m, src, err
}

func forSource(ctx context.Context, q *sqlcgen.Queries, l Listing) (sqlcgen.Medium, sqlcgen.MediaSource, error) {
	src, err := q.GetMediaSourceByIdentity(ctx, sqlcgen.GetMediaSourceByIdentityParams{
		PackageName: l.Extension.PackageName, ExternalID: l.ExternalID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return create(ctx, q, l)
	}
	if err != nil {
		return sqlcgen.Medium{}, src, fmt.Errorf("look up source %s/%s: %w", l.Extension.PackageName, l.ExternalID, err)
	}
	oldName := src.Title
	if src, err = q.UpdateMediaSourceListing(ctx, sqlcgen.UpdateMediaSourceListingParams{
		ExtensionName: l.Extension.Name, Title: l.Title, CoverUrl: nullString(l.CoverURL),
		Description: nullString(l.Description), Status: nullString(l.Status),
		Author: nullString(l.Author), Artist: nullString(l.Artist), ID: src.ID,
	}); err != nil {
		return sqlcgen.Medium{}, src, fmt.Errorf("update source %d: %w", src.ID, err)
	}
	if src.Title != oldName {
		if err := recordSourceName(ctx, q, src); err != nil {
			return sqlcgen.Medium{}, src, err
		}
	}
	if src.Priority != 0 {
		m, err := q.GetMedia(ctx, src.MediaID)
		return m, src, err
	}
	m, err := applyListing(ctx, q, src.MediaID, l)
	return m, src, err
}

// create makes a title from an entry no title has yet, with the entry as its only source.
func create(ctx context.Context, q *sqlcgen.Queries, l Listing) (sqlcgen.Medium, sqlcgen.MediaSource, error) {
	key, err := freeKey(ctx, q, Key(l.Extension.PackageName, l.ExternalID))
	if err != nil {
		return sqlcgen.Medium{}, sqlcgen.MediaSource{}, err
	}
	m, err := q.InsertSourceMedia(ctx, sqlcgen.InsertSourceMediaParams{
		ExtensionID:   sql.NullInt64{Int64: l.Extension.ID, Valid: true},
		ExtensionName: l.Extension.Name,
		ExternalID:    l.ExternalID,
		ContentType:   l.Extension.ContentType,
		Title:         l.Title,
		CoverPath:     nullString(l.CoverURL),
		Description:   nullString(l.Description),
		Status:        nullString(l.Status),
		Author:        nullString(l.Author),
		Artist:        nullString(l.Artist),
		WithDetails:   l.WithDetails,
		SyncKey:       nullString(key),
	})
	if err != nil {
		return m, sqlcgen.MediaSource{}, fmt.Errorf("create title for %s/%s: %w", l.Extension.PackageName, l.ExternalID, err)
	}
	src, err := q.CreateMediaSource(ctx, sourceParams(m.ID, l, 0))
	if err != nil {
		return m, src, fmt.Errorf("attach source to new title %d: %w", m.ID, err)
	}
	return m, src, recordSourceName(ctx, q, src)
}

func sourceParams(mediaID int64, l Listing, priority int64) sqlcgen.CreateMediaSourceParams {
	return sqlcgen.CreateMediaSourceParams{
		MediaID:       mediaID,
		Kind:          "extension",
		ExtensionID:   sql.NullInt64{Int64: l.Extension.ID, Valid: true},
		ExtensionName: l.Extension.Name,
		PackageName:   l.Extension.PackageName,
		ExternalID:    l.ExternalID,
		Title:         l.Title,
		CoverUrl:      nullString(l.CoverURL),
		Description:   nullString(l.Description),
		Status:        nullString(l.Status),
		Author:        nullString(l.Author),
		Artist:        nullString(l.Artist),
		Priority:      priority,
	}
}

func freeKey(ctx context.Context, q *sqlcgen.Queries, key string) (string, error) {
	taken, err := q.SyncKeyTaken(ctx, sql.NullString{String: key, Valid: true})
	if err != nil {
		return "", fmt.Errorf("check sync key: %w", err)
	}
	if taken {
		return "", nil
	}
	return key, nil
}

func applyListing(ctx context.Context, q *sqlcgen.Queries, mediaID int64, l Listing) (sqlcgen.Medium, error) {
	if l.WithDetails {
		m, err := q.UpdateMediaDetails(ctx, sqlcgen.UpdateMediaDetailsParams{
			Title: l.Title, CoverPath: nullString(l.CoverURL), Description: nullString(l.Description),
			Status: nullString(l.Status), Author: nullString(l.Author), Artist: nullString(l.Artist), ID: mediaID,
		})
		if err != nil {
			return m, fmt.Errorf("update title %d: %w", mediaID, err)
		}
		return m, nil
	}
	m, err := q.UpdateMediaBare(ctx, sqlcgen.UpdateMediaBareParams{Title: l.Title, CoverPath: nullString(l.CoverURL), ID: mediaID})
	if err != nil {
		return m, fmt.Errorf("update title %d: %w", mediaID, err)
	}
	return m, nil
}

// listedGenres keeps the genres a search listed for a source that has none yet; it reports whether the title's genres changed.
func listedGenres(ctx context.Context, q *sqlcgen.Queries, src sqlcgen.MediaSource, l Listing) (bool, error) {
	if l.WithDetails || len(l.Genres) == 0 {
		return false, nil
	}
	has, err := q.SourceHasGenres(ctx, src.ID)
	if err != nil || has {
		return false, err
	}
	if err := SetSourceGenres(ctx, q, src.ID, l.Genres); err != nil {
		return false, err
	}
	if src.Priority != 0 {
		return false, nil
	}
	return true, Resolve(ctx, q, src.MediaID)
}

// EnsureLocalSource returns a local-library title's source, creating it if the title has none yet.
func EnsureLocalSource(ctx context.Context, q *sqlcgen.Queries, m sqlcgen.Medium) (sqlcgen.MediaSource, error) {
	src, err := q.GetLocalMediaSource(ctx, m.ID)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return src, err
	}
	src, err = q.CreateMediaSource(ctx, sqlcgen.CreateMediaSourceParams{
		MediaID: m.ID, Kind: "local", ExtensionName: m.ExtensionName, ExternalID: m.ExternalID, Title: m.Title,
		Description: m.Description, Status: m.Status, Author: m.Author, Artist: m.Artist,
	})
	if err != nil {
		return src, err
	}
	return src, recordSourceName(ctx, q, src)
}
