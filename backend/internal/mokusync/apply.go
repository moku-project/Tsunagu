package mokusync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Apply merges ops from another instance and writes the results into the library.
func (e *Engine) Apply(ctx context.Context, ops []Op) error {
	return e.write(ctx, func(tx *sql.Tx) error { return e.apply(ctx, tx, ops) })
}

func (e *Engine) apply(ctx context.Context, tx *sql.Tx, ops []Op) error {
	// Local edits not captured yet must become ops first, so they compete with these by clock.
	if _, err := e.capture(ctx, tx); err != nil {
		return err
	}
	var baseline int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM sync_dirty`).Scan(&baseline); err != nil {
		return err
	}
	changed := map[target]bool{}
	var order []target
	for _, op := range ops {
		if err := op.validate(); err != nil {
			return err
		}
		ok, err := e.applyOp(ctx, tx, op)
		if err != nil {
			return err
		}
		t := target{op.Kind, op.Key, op.Field}
		if ok && !changed[t] {
			changed[t] = true
			order = append(order, t)
		}
	}
	folderChanged := false
	for _, t := range order {
		folderChanged = folderChanged || t.kind == KindFolder
	}
	var before map[string]bool
	if folderChanged {
		ids, err := customFolders(ctx, tx)
		if err != nil {
			return err
		}
		before = ids
	}
	for _, t := range order {
		if err := e.project(ctx, tx, t); err != nil {
			return fmt.Errorf("project %s %q %s: %w", t.kind, t.key, t.field, err)
		}
		switch t.kind {
		case KindTitleSource:
			if err := e.noteRegrouped(ctx, tx, t); err != nil {
				return err
			}
		case KindTitleOrder:
			if err := e.noteReordered(ctx, tx, t); err != nil {
				return err
			}
		}
	}
	if folderChanged {
		if err := e.mergeArrivedFolders(ctx, tx, before); err != nil {
			return fmt.Errorf("merge same-name folders: %w", err)
		}
	}
	if len(order) > 0 {
		e.remoteChanged.Store(true)
	}
	// The projection fired the triggers; those records describe remote changes, not local ones.
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_dirty WHERE id > ?`, baseline); err != nil {
		return fmt.Errorf("clear projected changes: %w", err)
	}
	return nil
}

// applyOp merges one op into the CRDT state. It reports whether the visible value changed.
func (e *Engine) applyOp(ctx context.Context, tx *sql.Tx, op Op) (bool, error) {
	var seen int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT seq FROM sync_vv WHERE origin = ?), 0)`, op.Origin).Scan(&seen); err != nil {
		return false, err
	}
	if op.Seq <= seen {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sync_vv (origin, seq) VALUES (?, ?)
		ON CONFLICT(origin) DO UPDATE SET seq = excluded.seq`, op.Origin, op.Seq); err != nil {
		return false, fmt.Errorf("advance version vector: %w", err)
	}
	e.newOps = true
	clock, err := ParseClock(op.Clock)
	if err != nil {
		return false, err
	}
	e.hlc.Observe(clock)

	switch op.Type {
	case OpSet:
		var curClock, curOrigin string
		var curSeq int64
		err := tx.QueryRowContext(ctx, `SELECT clock, origin, seq FROM sync_registers WHERE kind = ? AND key = ? AND field = ?`,
			op.Kind, op.Key, op.Field).Scan(&curClock, &curOrigin, &curSeq)
		switch {
		case err == nil:
			cur, err := ParseClock(curClock)
			if err != nil {
				return false, err
			}
			if !cur.Less(clock) {
				return false, nil
			}
			// The old winner can never win again, so no peer needs it.
			if _, err := tx.ExecContext(ctx, `DELETE FROM sync_ops WHERE origin = ? AND seq = ?`, curOrigin, curSeq); err != nil {
				return false, err
			}
		case !errors.Is(err, sql.ErrNoRows):
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_registers (kind, key, field, value, clock, origin, seq) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(kind, key, field) DO UPDATE SET value = excluded.value, clock = excluded.clock, origin = excluded.origin, seq = excluded.seq`,
			op.Kind, op.Key, op.Field, string(op.Value), op.Clock, op.Origin, op.Seq); err != nil {
			return false, fmt.Errorf("write register: %w", err)
		}
		return true, insertOp(ctx, tx, op)

	case OpAdd:
		var removed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sync_set_removed WHERE tag = ?)`, op.Tag()).Scan(&removed); err != nil {
			return false, err
		}
		if removed {
			return false, nil
		}
		was, err := present(ctx, tx, op.Kind, op.Key, op.Field)
		if err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sync_set_adds (kind, key, element, tag, clock) VALUES (?, ?, ?, ?, ?)`,
			op.Kind, op.Key, op.Field, op.Tag(), op.Clock); err != nil {
			return false, err
		}
		return !was, insertOp(ctx, tx, op)

	case OpRemove:
		was, err := present(ctx, tx, op.Kind, op.Key, op.Field)
		if err != nil {
			return false, err
		}
		for _, tag := range op.Tags {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sync_set_removed (tag) VALUES (?)`, tag); err != nil {
				return false, err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM sync_set_adds WHERE tag = ?`, tag); err != nil {
				return false, err
			}
			origin, seq, _ := parseTag(tag)
			// A removed add is dead everywhere the remove reaches; the remove itself is the tombstone.
			if _, err := tx.ExecContext(ctx, `DELETE FROM sync_ops WHERE origin = ? AND seq = ? AND type = 'add'`, origin, seq); err != nil {
				return false, err
			}
		}
		now, err := present(ctx, tx, op.Kind, op.Key, op.Field)
		if err != nil {
			return false, err
		}
		return was && !now, insertOp(ctx, tx, op)
	}
	return false, fmt.Errorf("unknown op type %q", op.Type)
}

func insertOp(ctx context.Context, tx *sql.Tx, op Op) error {
	var tags any
	if len(op.Tags) > 0 {
		b, _ := json.Marshal(op.Tags)
		tags = string(b)
	}
	var value any
	if op.Value != nil {
		value = string(op.Value)
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO sync_ops (origin, seq, clock, kind, key, field, type, value, tags)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, op.Origin, op.Seq, op.Clock, op.Kind, op.Key, op.Field, string(op.Type), value, tags)
	if err != nil {
		return fmt.Errorf("log op: %w", err)
	}
	return nil
}

func present(ctx context.Context, q querier, kind, key, element string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sync_set_adds WHERE kind = ? AND key = ? AND element = ?)`, kind, key, element).Scan(&ok)
	return ok, err
}

func liveTags(ctx context.Context, q querier, kind, key, element string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT tag FROM sync_set_adds WHERE kind = ? AND key = ? AND element = ? ORDER BY tag`, kind, key, element)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tags []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// noteReordered records a title whose active source may have changed, and with it its genres.
func (e *Engine) noteReordered(ctx context.Context, tx *sql.Tx, t target) error {
	title, ok, err := resolveMedia(ctx, tx, t.key)
	if err != nil || !ok {
		return err
	}
	if e.regrouped == nil {
		e.regrouped = map[int64]bool{}
	}
	e.regrouped[title] = true
	return nil
}

// noteRegrouped records the title a source sync moved, and the title the source now sits in.
func (e *Engine) noteRegrouped(ctx context.Context, tx *sql.Tx, t target) error {
	if e.regrouped == nil {
		e.regrouped = map[int64]bool{}
	}
	title, ok, err := resolveMedia(ctx, tx, t.key)
	if err != nil {
		return err
	}
	if ok {
		e.regrouped[title] = true
	}
	holder, ok, err := mediaBySource(ctx, tx, t.field)
	if err != nil {
		return err
	}
	if ok {
		e.regrouped[holder] = true
	}
	return nil
}
