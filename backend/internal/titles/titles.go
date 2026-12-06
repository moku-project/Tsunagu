// Package titles keeps titles and their sources. A title is a media row; its sources are media_sources
// rows in order, the first (priority 0) being the active one. A title's chapter list and details come
// from its active source; the other sources are kept with what they say about the entry. Folders,
// trackers and history belong to the title, so adding, switching or removing sources leaves them alone.
//
// Package functions take a sqlcgen.Queries the caller may have bound to a transaction; Store runs each
// operation in a transaction of its own.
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

// ForSource returns the title an entry belongs to and the entry's source, creating both when the entry
// is new. The source always takes the listing; the title takes it only from its active source.
func ForSource(ctx context.Context, q *sqlcgen.Queries, l Listing) (sqlcgen.Medium, sqlcgen.MediaSource, error) {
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

// freeKey returns key unless a title already answers to it, as a title split away from the one first
// added from this source would: it gets no key rather than be mistaken for the original elsewhere.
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
