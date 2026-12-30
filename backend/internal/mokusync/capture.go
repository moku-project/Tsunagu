package mokusync

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// enqueueExisting records the library as it stood before sync existed, since the triggers only see later writes.
func enqueueExisting(ctx context.Context, db querier) error {
	const now = `CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)`
	for _, q := range []string{
		`INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
			SELECT 'folder', sync_id, '*', 'set', ` + now + ` FROM folders WHERE sync_id IS NOT NULL ORDER BY id`,
		`INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
			SELECT 'library', '', mk.key, 'add', ` + now + ` FROM media m JOIN sync_media_keys mk ON mk.media_id = m.id
			WHERE m.added_at IS NOT NULL ORDER BY m.id`,
		`INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
			SELECT 'folder_member', f.sync_id, mk.key, 'add', ` + now + ` FROM media_folders mf
			JOIN folders f ON f.id = mf.folder_id JOIN sync_media_keys mk ON mk.media_id = mf.media_id
			WHERE f.sync_id IS NOT NULL ORDER BY mf.media_id, mf.folder_id`,
		`INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
			SELECT 'chapter', ck.key, f.field, 'set', ` + now + ` FROM reading_progress rp
			JOIN sync_chapter_keys ck ON ck.chapter_id = rp.chapter_id,
			(SELECT 'completed' AS field UNION ALL SELECT 'position') f ORDER BY rp.id`,
		`INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
			SELECT 'chapter', ck.key, 'bookmarked', 'set', ` + now + ` FROM chapters c
			JOIN sync_chapter_keys ck ON ck.chapter_id = c.id WHERE c.bookmarked ORDER BY c.id`,
		// Titles read from more than one source share them all, and their order.
		`INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
			SELECT 'title_source', m.sync_key, s.package_name || char(31) || s.external_id, 'add', ` + now + `
			FROM media_sources s JOIN media m ON m.id = s.media_id
			WHERE m.sync_key IS NOT NULL AND s.kind = 'extension' AND s.package_name != ''
				AND (SELECT COUNT(*) FROM media_sources o WHERE o.media_id = s.media_id) > 1 ORDER BY s.id`,
		`INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
			SELECT 'title_order', m.sync_key, 'order', 'set', ` + now + ` FROM media m
			WHERE m.sync_key IS NOT NULL AND (SELECT COUNT(*) FROM media_sources o WHERE o.media_id = m.id) > 1 ORDER BY m.id`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("record existing library: %w", err)
		}
	}
	return nil
}

// Capture turns local writes recorded by the triggers into ops. It returns how many ops it created.
func (e *Engine) Capture(ctx context.Context) (int, error) {
	// Checked before taking the write lock, so an idle library costs one read per tick.
	var pending bool
	if err := e.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sync_dirty)`).Scan(&pending); err != nil {
		return 0, fmt.Errorf("check sync_dirty: %w", err)
	}
	if !pending {
		return 0, nil
	}
	n := 0
	err := e.write(ctx, func(tx *sql.Tx) error {
		var err error
		n, err = e.capture(ctx, tx)
		return err
	})
	return n, err
}

type dirtyRow struct {
	id                   int64
	kind, key, field, op string
	recordedAt           int64
}

type target struct{ kind, key, field string }

func (e *Engine) capture(ctx context.Context, tx *sql.Tx) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, key, field, op, recorded_at FROM sync_dirty ORDER BY id`)
	if err != nil {
		return 0, fmt.Errorf("read sync_dirty: %w", err)
	}
	var dirty []dirtyRow
	for rows.Next() {
		var d dirtyRow
		if err := rows.Scan(&d.id, &d.kind, &d.key, &d.field, &d.op, &d.recordedAt); err != nil {
			rows.Close()
			return 0, err
		}
		dirty = append(dirty, d)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(dirty) == 0 {
		return 0, nil
	}

	n := 0
	// Registers only need their latest value, so repeated writes to one field become one op.
	seen := map[target]bool{}
	for i := len(dirty) - 1; i >= 0; i-- {
		d := dirty[i]
		if d.kind != KindChapter && d.kind != KindFolder && d.kind != KindSession && d.kind != KindReadingDay && d.kind != KindTitleOrder && d.kind != KindTitleMatch {
			continue
		}
		t := target{d.kind, d.key, d.field}
		if seen[t] {
			dirty[i].op = "skip"
			continue
		}
		seen[t] = true
	}
	for _, d := range dirty {
		wall := d.recordedAt
		if e.wall != nil {
			wall = e.wall()
		}
		var made int
		var err error
		switch {
		case d.op == "skip":
		case d.kind == KindChapter:
			made, err = e.captureChapter(ctx, tx, d, wall)
		case d.kind == KindFolder:
			made, err = e.captureFolder(ctx, tx, d, wall)
		case d.kind == KindSession:
			made, err = e.captureSession(ctx, tx, d.key, wall)
		case d.kind == KindReadingDay:
			made, err = e.captureReadingDay(ctx, tx, d.key, wall)
		case d.kind == KindTitleSource:
			made, err = e.captureMember(ctx, tx, d, wall)
		case d.kind == KindTitleOrder:
			made, err = e.captureTitleOrder(ctx, tx, d, wall)
		case d.kind == KindTitleMatch:
			made, err = e.captureTitleMatch(ctx, tx, d, wall)
		case d.kind == KindLibrary || d.kind == KindFolderMember:
			made, err = e.captureMember(ctx, tx, d, wall)
			if err == nil && d.kind == KindLibrary {
				var info int
				info, err = e.captureTitleInfo(ctx, tx, d.field, d.op == "add", wall)
				made += info
			}
		}
		if err != nil {
			return n, err
		}
		n += made
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_dirty WHERE id <= ?`, dirty[len(dirty)-1].id); err != nil {
		return n, fmt.Errorf("clear sync_dirty: %w", err)
	}
	return n, nil
}

func (e *Engine) captureChapter(ctx context.Context, tx *sql.Tx, d dirtyRow, wall int64) (int, error) {
	state, ok, err := readChapter(ctx, tx, d.key)
	if err != nil || !ok {
		return 0, err
	}
	v, ok := state[d.field]
	if !ok {
		return 0, nil
	}
	return e.emitSet(ctx, tx, d.kind, d.key, d.field, v, wall)
}

func (e *Engine) captureFolder(ctx context.Context, tx *sql.Tx, d dirtyRow, wall int64) (int, error) {
	fields, ok, err := readFolder(ctx, tx, d.key)
	if err != nil {
		return 0, err
	}
	if !ok {
		// A folder merged into another loses its row here, but it wasn't deleted.
		if canon, err := canonicalFolder(ctx, tx, d.key); err != nil || canon != d.key {
			return 0, err
		}
		return e.emitSet(ctx, tx, KindFolder, d.key, "deleted", json.RawMessage("true"), wall)
	}
	n := 0
	for _, f := range folderFields {
		made, err := e.emitSet(ctx, tx, KindFolder, d.key, f, fields[f], wall)
		if err != nil {
			return n, err
		}
		n += made
	}
	return n, nil
}

func (e *Engine) captureMember(ctx context.Context, tx *sql.Tx, d dirtyRow, wall int64) (int, error) {
	keys := []string{d.key}
	if d.kind == KindFolderMember {
		canon, err := canonicalFolder(ctx, tx, d.key)
		if err != nil {
			return 0, err
		}
		if keys, err = folderAliases(ctx, tx, canon); err != nil {
			return 0, err
		}
	}
	tags := make([][]string, len(keys))
	found := false
	for i, k := range keys {
		var err error
		if tags[i], err = liveTags(ctx, tx, d.kind, k, d.field); err != nil {
			return 0, err
		}
		found = found || len(tags[i]) > 0
	}
	if d.op == "add" {
		if found {
			return 0, nil
		}
		return 1, e.emit(ctx, tx, Op{Kind: d.kind, Key: keys[0], Field: d.field, Type: OpAdd}, wall)
	}
	// A removal covers folders merged into this one too, or their copy would keep the title shown.
	n := 0
	for i, k := range keys {
		if len(tags[i]) == 0 {
			continue
		}
		if err := e.emit(ctx, tx, Op{Kind: d.kind, Key: k, Field: d.field, Type: OpRemove, Tags: tags[i]}, wall); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (e *Engine) mergeArrivedFolders(ctx context.Context, tx *sql.Tx, before map[string]bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT lower(trim(name)), sync_id FROM folders WHERE kind = 'custom' ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	type pair struct{ a, b string }
	var pairs []pair
	local := map[string]string{} // name -> smallest folder this device already had
	var arrived [][2]string
	for rows.Next() {
		var name, id string
		if err := rows.Scan(&name, &id); err != nil {
			rows.Close()
			return err
		}
		if before[id] {
			if _, ok := local[name]; !ok {
				local[name] = id
			}
		} else {
			arrived = append(arrived, [2]string{name, id})
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, a := range arrived {
		if l, ok := local[a[0]]; ok {
			pairs = append(pairs, pair{a[1], l})
		}
	}
	wall := nowMillis()
	if e.wall != nil {
		wall = e.wall()
	}
	for _, p := range pairs {
		// The smaller ID wins, so every device that merges the same pair picks the same direction.
		winner, loser := min(p.a, p.b), max(p.a, p.b)
		if err := e.emit(ctx, tx, Op{Kind: KindFolder, Key: loser, Field: "merged_into", Type: OpSet, Value: mustJSON(winner)}, wall); err != nil {
			return err
		}
		if err := e.project(ctx, tx, target{KindFolder, loser, "merged_into"}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) emitSet(ctx context.Context, tx *sql.Tx, kind, key, field string, value json.RawMessage, wall int64) (int, error) {
	var cur string
	err := tx.QueryRowContext(ctx, `SELECT value FROM sync_registers WHERE kind = ? AND key = ? AND field = ?`, kind, key, field).Scan(&cur)
	if err == nil && bytes.Equal([]byte(cur), value) {
		return 0, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read register: %w", err)
	}
	return 1, e.emit(ctx, tx, Op{Kind: kind, Key: key, Field: field, Type: OpSet, Value: value}, wall)
}

func (e *Engine) emit(ctx context.Context, tx *sql.Tx, op Op, wall int64) error {
	var seq string
	if err := tx.QueryRowContext(ctx, `UPDATE sync_meta SET value = CAST(value AS INTEGER) + 1 WHERE key = 'seq' RETURNING value`).Scan(&seq); err != nil {
		return fmt.Errorf("next seq: %w", err)
	}
	n, err := strconv.ParseInt(seq, 10, 64)
	if err != nil {
		return err
	}
	op.Origin, op.Seq, op.Clock = e.node, n, e.hlc.Now(wall).String()
	_, err = e.applyOp(ctx, tx, op)
	return err
}
