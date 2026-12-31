package tracker

import (
	"context"
	"math"
	"time"

	"tsunagu/backend/internal/chapternum"
)

// maxRead is in whole chapters, the only unit trackers store.
func (m *Manager) maxRead(ctx context.Context, mediaID int64) (float64, error) {
	n, err := m.q.MaxReadChapterNumber(ctx, mediaID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		return math.Floor(n), nil
	}
	rows, err := m.q.ListCompletedChapterTitles(ctx, mediaID)
	if err != nil {
		return 0, err
	}
	best := 0.0
	for _, r := range rows {
		v := 0.0
		if r.Number.Valid && r.Number.Float64 > 0 {
			v = r.Number.Float64
		} else if r.Title.Valid {
			v = chapternum.FromTitle(r.Title.String)
		}
		if v > best {
			best = v
		}
	}
	return math.Floor(best), nil
}

// Keep existing dates: stamping today would overwrite real tracker history.
func advanceStatus(t *Track) {
	now := time.Now()
	if t.Status == StatusPlanToRead || t.Status == 0 {
		t.Status = StatusReading
		if t.StartedAt == nil {
			t.StartedAt = &now
		}
	}
	if t.TotalChapters > 0 && t.LastChapterRead >= float64(t.TotalChapters) &&
		(t.Status == StatusReading || t.Status == StatusRereading) {
		t.Status = StatusCompleted
		if t.FinishedAt == nil {
			t.FinishedAt = &now
		}
	}
}
