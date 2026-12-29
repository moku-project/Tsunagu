package mokusync

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
)

// VersionVector returns the highest seq this instance has from each origin.
func (e *Engine) VersionVector(ctx context.Context) (VersionVector, error) {
	return versionVector(ctx, e.db)
}

func versionVector(ctx context.Context, q querier) (VersionVector, error) {
	rows, err := q.QueryContext(ctx, `SELECT origin, seq FROM sync_vv`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	vv := VersionVector{}
	for rows.Next() {
		var o string
		var s int64
		if err := rows.Scan(&o, &s); err != nil {
			return nil, err
		}
		vv[o] = s
	}
	return vv, rows.Err()
}

// mergeVV adopts other's entries after a complete delta from it: everything it had is now reflected here.
func mergeVV(ctx context.Context, tx *sql.Tx, other VersionVector) error {
	for origin, seq := range other {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_vv (origin, seq) VALUES (?, ?)
			ON CONFLICT(origin) DO UPDATE SET seq = MAX(seq, excluded.seq)`, origin, seq); err != nil {
			return err
		}
	}
	return nil
}

// opsSince returns the ops a peer at vv lacks, oldest first per origin, up to limit.
func opsSince(ctx context.Context, q querier, vv VersionVector, limit int) ([]Op, bool, error) {
	mine, err := versionVector(ctx, q)
	if err != nil {
		return nil, false, err
	}
	origins := make([]string, 0, len(mine))
	for o, s := range mine {
		if s > vv[o] {
			origins = append(origins, o)
		}
	}
	sort.Strings(origins)
	var out []Op
	for _, o := range origins {
		rows, err := q.QueryContext(ctx, `SELECT origin, seq, clock, kind, key, field, type, value, tags FROM sync_ops
			WHERE origin = ? AND seq > ? ORDER BY seq LIMIT ?`, o, vv[o], limit-len(out)+1)
		if err != nil {
			return nil, false, err
		}
		for rows.Next() {
			if len(out) == limit {
				rows.Close()
				return out, true, nil
			}
			var op Op
			var typ string
			var value, tags sql.NullString
			if err := rows.Scan(&op.Origin, &op.Seq, &op.Clock, &op.Kind, &op.Key, &op.Field, &typ, &value, &tags); err != nil {
				rows.Close()
				return nil, false, err
			}
			op.Type = OpType(typ)
			if value.Valid {
				op.Value = json.RawMessage(value.String)
			}
			if tags.Valid {
				if err := json.Unmarshal([]byte(tags.String), &op.Tags); err != nil {
					rows.Close()
					return nil, false, err
				}
			}
			out = append(out, op)
		}
		if err := rows.Close(); err != nil {
			return nil, false, err
		}
	}
	return out, false, nil
}
