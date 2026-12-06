package graph

import (
	"context"
	"strconv"

	"tsunagu/backend/internal/api/graph/model"
	"tsunagu/backend/internal/db/sqlcgen"
)

func toTitleName(t sqlcgen.MediaTitle) *model.TitleName {
	out := &model.TitleName{Name: t.Name, Origin: t.Origin}
	if t.SourceID.Valid {
		id := strconv.FormatInt(t.SourceID.Int64, 10)
		out.SourceID = &id
	}
	if t.Provider != "" {
		out.Provider = &t.Provider
	}
	if t.Kind != "" {
		out.Kind = &t.Kind
	}
	return out
}

func limitOr(limit *int32, def int) int {
	if limit == nil || *limit <= 0 {
		return def
	}
	return int(*limit)
}

// mediaByIDs loads titles by id in one query, keyed by id.
func (r *queryResolver) mediaByIDs(ctx context.Context, ids []int64) (map[int64]*model.Media, error) {
	out := make(map[int64]*model.Media, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.Q.ListMediaByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, m := range rows {
		out[m.ID] = toMedia(m, r.MediaDir)
	}
	return out, nil
}
