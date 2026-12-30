package dataset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/metadata"
)

const indexFile = "tsunagu-index.sqlite"

// indexVersion changes with nameKeys or the index's tables; an index of another version is rebuilt from the dump.
const indexVersion = 2

// kept is a dump left on disk after its import, with an index of its names and AniList entries so one title matches without reading it whole.
type kept struct {
	dump  metadata.Dump
	index *sql.DB
}

// openKept opens the dump kept in dir; rebuilt says its index was of another version and made again.
func openKept(ctx context.Context, dl metadata.Download, dir string) (k *kept, rebuilt bool, err error) {
	path := filepath.Join(dir, indexFile)
	if _, err := os.Stat(path); err != nil {
		return nil, false, err
	}
	d, err := dl.Open(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	ix, err := openIndex(ctx, path)
	if errors.Is(err, errStaleIndex) {
		rebuilt = true
		if err = os.Remove(path); err == nil {
			if err = buildIndex(ctx, d, dir); err == nil {
				ix, err = openIndex(ctx, path)
			}
		}
	}
	if err != nil {
		d.Close()
		return nil, false, err
	}
	return &kept{dump: d, index: ix}, rebuilt, nil
}

var errStaleIndex = errors.New("index of another version")

func openIndex(ctx context.Context, path string) (*sql.DB, error) {
	ix, err := db.OpenRaw(path)
	if err != nil {
		return nil, err
	}
	var v int
	if err := ix.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil || v != indexVersion {
		ix.Close()
		if err == nil {
			err = errStaleIndex
		}
		return nil, err
	}
	return ix, nil
}

func (k *kept) Close() {
	k.dump.Close()
	k.index.Close()
}

// buildIndex writes the index of a dump into dir, keyed the way matching compares names.
func buildIndex(ctx context.Context, d metadata.Dump, dir string) error {
	conn, err := db.OpenRaw(filepath.Join(dir, indexFile))
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE names (key INTEGER NOT NULL, entry INTEGER NOT NULL, strength INTEGER NOT NULL, PRIMARY KEY (key, entry)) WITHOUT ROWID;
		CREATE TABLE anilist (id INTEGER PRIMARY KEY, entry INTEGER NOT NULL);`); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	names, err := tx.PrepareContext(ctx, `INSERT INTO names VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET strength = max(strength, excluded.strength)`)
	if err != nil {
		return err
	}
	var werr error
	err = d.Names(ctx, func(e int64, name string, main bool) {
		for _, k := range nameKeys(name) {
			if _, err := names.ExecContext(ctx, k.key, e, strength(k, main)); err != nil && werr == nil {
				werr = err
			}
		}
	})
	if err != nil || werr != nil {
		return fmt.Errorf("index names: %w", errors.Join(err, werr))
	}
	links, err := tx.PrepareContext(ctx, `INSERT INTO anilist VALUES (?, ?) ON CONFLICT DO UPDATE SET entry = min(entry, excluded.entry)`)
	if err != nil {
		return err
	}
	err = d.AniList(ctx, func(e, al int64) {
		if _, err := links.ExecContext(ctx, al, e); err != nil && werr == nil {
			werr = err
		}
	})
	if err != nil || werr != nil {
		return fmt.Errorf("index AniList entries: %w", errors.Join(err, werr))
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, indexVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// match matches those of ids with no match yet against the kept dump.
func (k *kept) match(ctx context.Context, conn *sql.DB, src metadata.Source, ids []int64) (Result, error) {
	ours, err := loadTitles(ctx, sqlcgen.New(conn), src, ids)
	if err != nil {
		return Result{}, err
	}
	maps.DeleteFunc(ours, func(_ int64, t *title) bool { return t.stored != "" })
	if len(ours) == 0 {
		return Result{}, nil
	}
	byAniList, err := k.aniList(ctx, ours)
	if err != nil {
		return Result{}, err
	}
	cands, err := k.names(ctx, ours)
	if err != nil {
		return Result{}, err
	}
	return settle(ctx, conn, src, k.dump, ours, byAniList, cands)
}

func (k *kept) aniList(ctx context.Context, ours map[int64]*title) (map[int64]int64, error) {
	out := map[int64]int64{}
	for _, t := range ours {
		if t.anilist == 0 {
			continue
		}
		var e int64
		switch err := k.index.QueryRowContext(ctx, `SELECT entry FROM anilist WHERE id = ?`, t.anilist).Scan(&e); err {
		case nil:
			out[t.anilist] = e
		case sql.ErrNoRows:
		default:
			return nil, err
		}
	}
	return out, nil
}

func (k *kept) names(ctx context.Context, ours map[int64]*title) (tally, error) {
	titlesOf := byKey(ours)
	out := tally{}
	err := db.InChunks(slices.Collect(maps.Keys(titlesOf)), func(in string, args []any) error {
		rows, err := k.index.QueryContext(ctx, `SELECT key, entry, strength FROM names WHERE key IN `+in, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key, e int64
			var s int
			if err := rows.Scan(&key, &e, &s); err != nil {
				return err
			}
			for _, t := range titlesOf[key] {
				out.add(t.id, e, s)
			}
		}
		return rows.Err()
	})
	return out, err
}
