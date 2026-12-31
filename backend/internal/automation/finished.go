package automation

import (
	"context"
	"database/sql"
	"errors"
	"log"

	"tsunagu/backend/internal/db/sqlcgen"
)

// CompletedFolder is the folder finished titles are filed into, when the user has made one.
const CompletedFolder = "Completed"

// finished reports which ids are published to the end with every chapter read.
func (m *Manager) finished(ctx context.Context, ids []int64) (map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	done, err := m.q.ListFinishedMediaIDs(ctx, ids)
	if err != nil || len(done) == 0 {
		return nil, err
	}
	unread, err := m.q.CountUnreadChaptersByMediaIDs(ctx, done)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(done))
	for _, id := range done {
		out[id] = true
	}
	for _, u := range unread {
		if u.UnreadCount > 0 {
			delete(out, u.MediaID)
		}
	}
	return out, nil
}

func (m *Manager) fileIfFinished(ctx context.Context, mediaID int64) {
	media, err := m.q.GetMedia(ctx, mediaID)
	if err != nil || !media.AddedAt.Valid {
		return
	}
	folder, err := m.q.GetCustomFolderByName(ctx, CompletedFolder)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err == nil {
		var done map[int64]bool
		if done, err = m.finished(ctx, []int64{mediaID}); err == nil && done[mediaID] {
			err = m.q.AddMediaToFolder(ctx, sqlcgen.AddMediaToFolderParams{MediaID: mediaID, FolderID: folder.ID})
		}
	}
	if err != nil {
		log.Printf("automation: file media %d as completed: %v", mediaID, err)
	}
}
