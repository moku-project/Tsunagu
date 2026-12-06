package mokusync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"tsunagu/backend/internal/titles"
)

// A title can be read from several sources. Which ones, and in what order, is shared so a source added,
// switched to or removed on one device is on every device.
const (
	KindTitleSource = "title_source" // set keyed by title key, elements are source keys
	KindTitleOrder  = "title_order"  // key: title key; field "order", a JSON list of source keys, active first
)

// resolveMedia finds the local title a title key names: the title created under that key, a title it
// was merged into, the title that has the key's source, or the title that has any source the key's
// title is known to have.
func resolveMedia(ctx context.Context, q querier, key string) (int64, bool, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM media WHERE sync_key = ?1
		UNION ALL SELECT media_id FROM media_sync_aliases WHERE key = ?1 LIMIT 1`, key).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	if id, ok, err := mediaBySource(ctx, q, key); err != nil || ok {
		return id, ok, err
	}
	elements, err := titleSourceKeys(ctx, q, key)
	if err != nil {
		return 0, false, err
	}
	for _, src := range elements {
		if id, ok, err := mediaBySource(ctx, q, src); err != nil || ok {
			return id, ok, err
		}
	}
	return 0, false, nil
}

// mediaBySource finds the title that has the source a key names.
func mediaBySource(ctx context.Context, q querier, key string) (int64, bool, error) {
	p, ok := splitKey(key, 2)
	if !ok {
		return 0, false, nil
	}
	var id int64
	err := q.QueryRowContext(ctx, `SELECT media_id FROM media_sources
		WHERE kind = 'extension' AND package_name = ? AND external_id = ?`, p[0], p[1]).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

// resolveChapter finds a chapter by its key: its source's key and the chapter's ID on that source.
func resolveChapter(ctx context.Context, q querier, key string) (chapterID, mediaID int64, ok bool, err error) {
	p, ok := splitKey(key, 3)
	if !ok {
		return 0, 0, false, nil
	}
	err = q.QueryRowContext(ctx, `SELECT c.id, c.media_id FROM media_sources s JOIN chapters c ON c.source_id = s.id
		WHERE s.kind = 'extension' AND s.package_name = ? AND s.external_id = ? AND c.external_id = ?`,
		p[0], p[1], p[2]).Scan(&chapterID, &mediaID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	return chapterID, mediaID, err == nil, err
}

// titleSourceKeys lists the sources other devices say a title key has, active first. The shared order
// names every source, including the one the key itself names; sources added since the order was last
// shared follow it, and ones removed since are left out.
func titleSourceKeys(ctx context.Context, q querier, key string) ([]string, error) {
	var order []string
	if v, _, ok, err := register(ctx, q, KindTitleOrder, key, "order"); err != nil {
		return nil, err
	} else if ok {
		_ = json.Unmarshal(v, &order)
	}
	members, err := setElements(ctx, q, KindTitleSource, key)
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(members))
	for _, m := range members {
		in, err := present(ctx, q, KindTitleSource, key, m)
		if err != nil {
			return nil, err
		}
		live[m] = in
	}
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, k := range order {
		if in, member := live[k]; member && !in {
			continue // removed after the order was shared
		}
		add(k)
	}
	for _, m := range members {
		if live[m] {
			add(m)
		}
	}
	return out, nil
}

func setElements(ctx context.Context, q querier, kind, key string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT element FROM sync_set_adds WHERE kind = ? AND key = ? ORDER BY element`, kind, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// projectTitleSource attaches or detaches one source of a title as another device has it. Attaching a
// source that is a separate title here merges that title in, as on the device it came from.
func projectTitleSource(ctx context.Context, tx *sql.Tx, t target) (bool, error) {
	p, ok := splitKey(t.field, 2)
	if !ok {
		return true, nil
	}
	if split, err := splitIfMovedOut(ctx, tx, p[0], p[1]); err != nil || split {
		return err == nil, err
	}
	mediaID, ok, err := resolveMedia(ctx, tx, t.key)
	if err != nil || !ok {
		return false, err
	}
	in, err := present(ctx, tx, KindTitleSource, t.key, t.field)
	if err != nil {
		return false, err
	}
	if in {
		if _, err := titles.AttachIdentityTx(ctx, tx, mediaID, p[0], p[1]); err != nil {
			return false, fmt.Errorf("attach %s to title %d: %w", t.field, mediaID, err)
		}
		return true, nil
	}
	var sourceID, owner int64
	err = tx.QueryRowContext(ctx, `SELECT id, media_id FROM media_sources WHERE kind = 'extension'
		AND package_name = ? AND external_id = ?`, p[0], p[1]).Scan(&sourceID, &owner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != mediaID) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := titles.DetachTx(ctx, tx, sourceID); err != nil {
		return false, err
	}
	return true, nil
}

// splitIfMovedOut splits a source off the title it is on here when another device split it off: it
// arrived at the title its split key names (titles.SplitKey) and left the title it is on here. Removing it
// instead would delete its chapters and their progress on this device. Reports whether it split.
func splitIfMovedOut(ctx context.Context, tx *sql.Tx, pkg, ext string) (bool, error) {
	var sourceID int64
	var ownerKey sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT s.id, m.sync_key FROM media_sources s JOIN media m ON m.id = s.media_id
		WHERE s.kind = 'extension' AND s.package_name = ? AND s.external_id = ?`, pkg, ext).Scan(&sourceID, &ownerKey)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !ownerKey.Valid) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	src := titles.Key(pkg, ext)
	stays, err := present(ctx, tx, KindTitleSource, ownerKey.String, src)
	if err != nil || stays {
		return false, err
	}
	for _, k := range []string{src, src + titles.SplitSuffix} {
		if k == ownerKey.String {
			return false, nil // already the title of its own that key names
		}
		moved, err := present(ctx, tx, KindTitleSource, k, src)
		if err != nil {
			return false, err
		}
		if !moved {
			continue
		}
		if _, err := titles.SplitTx(ctx, tx, sourceID); err != nil {
			if errors.Is(err, titles.ErrLastSource) {
				return false, nil // nothing to split it from here
			}
			return false, fmt.Errorf("split %s off: %w", src, err)
		}
		return true, nil
	}
	return false, nil
}

// projectTitleOrder puts a title's sources in the order another device has them.
func projectTitleOrder(ctx context.Context, tx *sql.Tx, t target) (bool, error) {
	mediaID, ok, err := resolveMedia(ctx, tx, t.key)
	if err != nil || !ok {
		return false, err
	}
	v, _, ok, err := register(ctx, tx, KindTitleOrder, t.key, "order")
	if err != nil || !ok {
		return err == nil, err
	}
	var order []string
	if err := json.Unmarshal(v, &order); err != nil {
		return true, nil
	}
	return true, titles.OrderTx(ctx, tx, mediaID, order)
}

// readTitleOrder returns a title's sources as keys, active first.
func readTitleOrder(ctx context.Context, q querier, key string) (json.RawMessage, bool, error) {
	mediaID, ok, err := resolveMedia(ctx, q, key)
	if err != nil || !ok {
		return nil, false, err
	}
	rows, err := q.QueryContext(ctx, `SELECT package_name || char(31) || external_id FROM media_sources
		WHERE media_id = ? AND kind = 'extension' AND package_name != '' ORDER BY priority, id`, mediaID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	order := []string{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, false, err
		}
		order = append(order, k)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return mustJSON(order), true, nil
}

func (e *Engine) captureTitleOrder(ctx context.Context, tx *sql.Tx, d dirtyRow, wall int64) (int, error) {
	v, ok, err := readTitleOrder(ctx, tx, d.key)
	if err != nil || !ok {
		return 0, err
	}
	return e.emitSet(ctx, tx, KindTitleOrder, d.key, "order", v, wall)
}
