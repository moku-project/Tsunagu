package titles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

// Store runs the operations that change a title's sources, each in one transaction.
type Store struct {
	db *sql.DB
}

func New(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx, *sqlcgen.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx, sqlcgen.New(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

// Found is one entry's title and source, from ForSources.
type Found struct {
	Title  sqlcgen.Medium
	Source sqlcgen.MediaSource
}

// ForSource is ForSource in a transaction of its own.
func (s *Store) ForSource(ctx context.Context, l Listing) (sqlcgen.Medium, sqlcgen.MediaSource, error) {
	found, err := s.ForSources(ctx, []Listing{l})
	if err != nil {
		return sqlcgen.Medium{}, sqlcgen.MediaSource{}, err
	}
	return found[0].Title, found[0].Source, nil
}

// ForSources runs ForSource for several entries, like a page of search results, in one transaction.
func (s *Store) ForSources(ctx context.Context, listings []Listing) ([]Found, error) {
	run := func() ([]Found, error) {
		out := make([]Found, len(listings))
		err := s.tx(ctx, func(_ *sql.Tx, q *sqlcgen.Queries) error {
			for i, l := range listings {
				m, src, err := ForSource(ctx, q, l)
				if err != nil {
					return err
				}
				out[i] = Found{m, src}
			}
			return nil
		})
		return out, err
	}
	out, err := run()
	if db.IsUniqueViolation(err) {
		// Another request created one of these titles first; it's there now.
		out, err = run()
	}
	return out, err
}

// Attach adds an entry as a source of a title, after its current sources. An entry that already
// belongs to another title brings that title along: the two are merged, which force allows even when
// they are matched to different works.
func (s *Store) Attach(ctx context.Context, mediaID int64, l Listing, force bool) (src sqlcgen.MediaSource, err error) {
	err = s.tx(ctx, func(tx *sql.Tx, q *sqlcgen.Queries) error {
		title, err := q.GetMedia(ctx, mediaID)
		if err != nil {
			return fmt.Errorf("title %d: %w", mediaID, ErrNotFound)
		}
		if l.Extension.ContentType != title.ContentType {
			return ErrKindMismatch
		}
		existing, err := q.GetMediaSourceByIdentity(ctx, sqlcgen.GetMediaSourceByIdentityParams{
			PackageName: l.Extension.PackageName, ExternalID: l.ExternalID,
		})
		switch {
		case err == nil && existing.MediaID == mediaID:
			src = existing
			return nil
		case err == nil:
			if err := merge(ctx, tx, mediaID, existing.MediaID, force); err != nil {
				return err
			}
			src, err = q.GetMediaSource(ctx, existing.ID)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("look up source: %w", err)
		}
		next, err := q.NextMediaSourcePriority(ctx, mediaID)
		if err != nil {
			return err
		}
		if src, err = q.CreateMediaSource(ctx, sourceParams(mediaID, l, next)); err != nil {
			return err
		}
		return recordSourceName(ctx, q, src)
	})
	return src, err
}

// SetActive makes a source the one its title's chapters and details come from; the previous active
// source moves to second.
func (s *Store) SetActive(ctx context.Context, sourceID int64) (mediaID int64, err error) {
	err = s.tx(ctx, func(_ *sql.Tx, q *sqlcgen.Queries) error {
		src, err := q.GetMediaSource(ctx, sourceID)
		if err != nil {
			return fmt.Errorf("source %d: %w", sourceID, ErrNotFound)
		}
		mediaID = src.MediaID
		sources, err := q.ListMediaSources(ctx, src.MediaID)
		if err != nil {
			return err
		}
		return setOrder(ctx, q, append([]int64{sourceID}, without(sources, sourceID)...))
	})
	return mediaID, err
}

// setOrder gives the sources priorities 0, 1, 2... in the given order. Each title's priorities are
// unique, so the sources step out of the way first.
func setOrder(ctx context.Context, q *sqlcgen.Queries, order []int64) error {
	for i, id := range order {
		if err := q.SetMediaSourcePriority(ctx, sqlcgen.SetMediaSourcePriorityParams{Priority: int64(len(order) + i), ID: id}); err != nil {
			return err
		}
	}
	for i, id := range order {
		if err := q.SetMediaSourcePriority(ctx, sqlcgen.SetMediaSourcePriorityParams{Priority: int64(i), ID: id}); err != nil {
			return err
		}
	}
	return nil
}

func without(sources []sqlcgen.MediaSource, id int64) []int64 {
	out := make([]int64, 0, len(sources))
	for _, s := range sources {
		if s.ID != id {
			out = append(out, s.ID)
		}
	}
	return out
}

// Reorder sets the order of a title's sources; the first becomes active.
func (s *Store) Reorder(ctx context.Context, mediaID int64, order []int64) error {
	return s.tx(ctx, func(_ *sql.Tx, q *sqlcgen.Queries) error {
		sources, err := q.ListMediaSources(ctx, mediaID)
		if err != nil {
			return err
		}
		if len(order) != len(sources) {
			return ErrWrongSources
		}
		have := make(map[int64]bool, len(sources))
		for _, src := range sources {
			have[src.ID] = true
		}
		for _, id := range order {
			if !have[id] {
				return ErrWrongSources
			}
			delete(have, id)
		}
		return setOrder(ctx, q, order)
	})
}

// DeleteDownloads removes the downloaded files and download rows of the given chapters.
type DeleteDownloads func(ctx context.Context, chapterIDs []int64) error

// Remove detaches a source from its title, with its chapters, their downloads and reading state.
func (s *Store) Remove(ctx context.Context, sourceID int64, deleteDownloads DeleteDownloads) (mediaID int64, err error) {
	q := sqlcgen.New(s.db)
	src, err := q.GetMediaSource(ctx, sourceID)
	if err != nil {
		return 0, fmt.Errorf("source %d: %w", sourceID, ErrNotFound)
	}
	sources, err := q.ListMediaSources(ctx, src.MediaID)
	if err != nil {
		return src.MediaID, err
	}
	if len(sources) <= 1 {
		return src.MediaID, ErrLastSource
	}
	// Files first: the rows that say where they are go with the chapters.
	downloaded, err := q.ListDownloadedChapterIDsBySource(ctx, sourceID)
	if err != nil {
		return src.MediaID, err
	}
	if len(downloaded) > 0 {
		if deleteDownloads == nil {
			return src.MediaID, fmt.Errorf("source %d has downloads and nothing to delete them with", sourceID)
		}
		if err := deleteDownloads(ctx, downloaded); err != nil {
			return src.MediaID, fmt.Errorf("delete downloads of source %d: %w", sourceID, err)
		}
	}
	err = s.tx(ctx, func(tx *sql.Tx, q *sqlcgen.Queries) error {
		if err := detach(ctx, tx, sourceID); err != nil {
			return err
		}
		return setOrder(ctx, q, without(sources, sourceID))
	})
	return src.MediaID, err
}

// detach deletes a source and its chapters. Download rows don't cascade (they point at chapters by
// themselves), so they go first.
func detach(ctx context.Context, tx sqlcgen.DBTX, sourceID int64) error {
	q := sqlcgen.New(tx)
	src, err := q.GetMediaSource(ctx, sourceID)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM downloads WHERE chapter_id IN (SELECT id FROM chapters WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	if err := dropAlias(ctx, tx, src); err != nil {
		return err
	}
	return q.DeleteMediaSource(ctx, sourceID)
}

// dropAlias forgets that a source's key leads to its title, once the source leaves the title. A merged
// title's key stays as an alias of the title it merged into; left behind after the source is removed or
// split off, it went on answering for that title, and a title later made from the entry got no key of
// its own and never synced.
func dropAlias(ctx context.Context, tx sqlcgen.DBTX, src sqlcgen.MediaSource) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM media_sync_aliases WHERE key = ? AND media_id = ?`,
		Key(src.PackageName, src.ExternalID), src.MediaID)
	return err
}

// SplitSuffix marks the key of a title split off with the source its original title was first added
// from: that source's own key stays with the original title.
const SplitSuffix = "\x1fsplit"

// SplitKey is the key a title split off from title from takes: its source's own key, or that key marked
// with SplitSuffix when the original title keeps it. Every device derives the same key, so a split on one
// device is the same split on the others.
func SplitKey(from sqlcgen.Medium, src sqlcgen.MediaSource) string {
	k := Key(src.PackageName, src.ExternalID)
	if from.SyncKey.Valid && from.SyncKey.String == k {
		return k + SplitSuffix
	}
	return k
}

// Split moves a source and its chapters out into a title of its own, for an entry that turned out to
// be a different work. Its chapters keep their downloads, bookmarks and progress.
func (s *Store) Split(ctx context.Context, sourceID int64) (newTitle sqlcgen.Medium, err error) {
	err = s.tx(ctx, func(tx *sql.Tx, _ *sqlcgen.Queries) error {
		newTitle, err = split(ctx, tx, sourceID)
		return err
	})
	return newTitle, err
}

// split is Split in the caller's transaction; SplitTx runs it for a split another device made.
func split(ctx context.Context, tx sqlcgen.DBTX, sourceID int64) (sqlcgen.Medium, error) {
	q := sqlcgen.New(tx)
	src, err := q.GetMediaSource(ctx, sourceID)
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("source %d: %w", sourceID, ErrNotFound)
	}
	sources, err := q.ListMediaSources(ctx, src.MediaID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	if len(sources) <= 1 {
		return sqlcgen.Medium{}, ErrLastSource
	}
	from, err := q.GetMedia(ctx, src.MediaID)
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	if err := dropAlias(ctx, tx, src); err != nil {
		return sqlcgen.Medium{}, err
	}
	key, err := freeKey(ctx, q, SplitKey(from, src))
	if err != nil {
		return sqlcgen.Medium{}, err
	}
	// The title mirrors its active source's identity. If the leaving source is the active one, the next
	// source takes over first; otherwise the split title, made from the same entry, would collide with it.
	if _, err := tx.ExecContext(ctx, `UPDATE media_sources SET priority = 1 << 30 WHERE id = ?`, sourceID); err != nil {
		return sqlcgen.Medium{}, err
	}
	if err := setOrder(ctx, q, without(sources, sourceID)); err != nil {
		return sqlcgen.Medium{}, err
	}
	newTitle, err := q.InsertSourceMedia(ctx, sqlcgen.InsertSourceMediaParams{
		ExtensionID:   src.ExtensionID,
		ExtensionName: src.ExtensionName,
		ExternalID:    src.ExternalID,
		ContentType:   from.ContentType,
		Title:         firstNonEmpty(src.Title, from.Title),
		CoverPath:     src.CoverUrl,
		Description:   src.Description,
		Status:        src.Status,
		Author:        src.Author,
		Artist:        src.Artist,
		SyncKey:       nullString(key),
	})
	if err != nil {
		return sqlcgen.Medium{}, fmt.Errorf("create split title: %w", err)
	}
	// The split title is in the library if the title it came from was.
	if _, err := tx.ExecContext(ctx, `UPDATE media SET added_at = ? WHERE id = ?`, from.AddedAt, newTitle.ID); err != nil {
		return sqlcgen.Medium{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE reading_progress SET media_id = ?
		WHERE chapter_id IN (SELECT id FROM chapters WHERE source_id = ?)`, newTitle.ID, sourceID); err != nil {
		return sqlcgen.Medium{}, err
	}
	if err := q.MoveSourceChapters(ctx, sqlcgen.MoveSourceChaptersParams{ToMediaID: newTitle.ID, SourceID: sourceID}); err != nil {
		return sqlcgen.Medium{}, err
	}
	if err := q.MoveMediaSource(ctx, sqlcgen.MoveMediaSourceParams{ToMediaID: newTitle.ID, Priority: 0, ID: sourceID}); err != nil {
		return sqlcgen.Medium{}, err
	}
	if err := q.MoveSourceTitleNames(ctx, sqlcgen.MoveSourceTitleNamesParams{
		ToMediaID: newTitle.ID, SourceID: sql.NullInt64{Int64: sourceID, Valid: true},
	}); err != nil {
		return sqlcgen.Medium{}, err
	}
	// Moving the source recorded its arrival at the new title, which is all a merge needs (the old title
	// goes away). Here the old title stays, so other devices are told it left, which is how they know to
	// split it off too.
	if from.SyncKey.Valid {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
			VALUES ('title_source', ?, ?, 'remove', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER))`,
			from.SyncKey.String, Key(src.PackageName, src.ExternalID)); err != nil {
			return sqlcgen.Medium{}, err
		}
	}
	return q.GetMedia(ctx, newTitle.ID)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Merge folds one title into another: its sources go after into's, and its folders, trackers, names
// and history join into's. Each source keeps its own chapters and their reading state. The merged title
// is deleted. Titles matched to different metadata entries are refused with ErrDifferentWorks unless
// force is set.
func (s *Store) Merge(ctx context.Context, intoID, fromID int64, force bool) error {
	return s.tx(ctx, func(tx *sql.Tx, _ *sqlcgen.Queries) error {
		return merge(ctx, tx, intoID, fromID, force)
	})
}
