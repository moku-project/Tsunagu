package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Columns holding absolute file paths, some wrapped as zip://archive!entry or docx://file.
var localPathColumns = []struct{ table, column string }{
	{"manga_pages", "local_path"},
	{"novel_chapter_content", "local_path"},
	{"anime_episode_streams", "local_path"},
	{"media", "cover_local_path"},
	{"extensions", "icon_local_path"},
}

var localPathSchemes = []string{"zip://", "docx://"}

// RebaseLocalPaths points saved file paths at dataDir after the data dir moved, as iOS does on every app update.
// A path is moved only when it sits under an older copy of dataDir and the file exists at the new spot.
func RebaseLocalPaths(ctx context.Context, conn *sql.DB, dataDir string) (int, error) {
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return 0, err
	}
	parts := strings.Split(strings.Trim(filepath.ToSlash(dataDir), "/"), "/")
	if len(parts) < 2 {
		return 0, nil
	}
	marker := "/" + strings.Join(parts[max(0, len(parts)-3):], "/") + "/"
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	moved := 0
	for _, c := range localPathColumns {
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(
			`SELECT rowid, %[2]s FROM %[1]s WHERE instr(%[2]s, ?) > 0 AND instr(%[2]s, ?) = 0`, c.table, c.column),
			marker, dataDir+"/")
		if err != nil {
			return 0, fmt.Errorf("%s: %w", c.table, err)
		}
		type change struct {
			id   int64
			path string
		}
		var changes []change
		for rows.Next() {
			var id int64
			var path string
			if err := rows.Scan(&id, &path); err != nil {
				rows.Close()
				return 0, err
			}
			if next, ok := rebasePath(path, marker, dataDir); ok {
				changes = append(changes, change{id, next})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, ch := range changes {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET %s = ? WHERE rowid = ?`, c.table, c.column), ch.path, ch.id); err != nil {
				return 0, err
			}
		}
		moved += len(changes)
	}
	return moved, tx.Commit()
}

func rebasePath(path, marker, dataDir string) (string, bool) {
	scheme := ""
	for _, s := range localPathSchemes {
		if strings.HasPrefix(path, s) {
			scheme = s
		}
	}
	rest := path[len(scheme):]
	i := strings.Index(rest, marker)
	if i < 0 {
		return "", false
	}
	next := dataDir + "/" + rest[i+len(marker):]
	file := next
	if scheme == "zip://" {
		if j := strings.LastIndex(file, "!"); j >= 0 {
			file = file[:j]
		}
	}
	if _, err := os.Stat(file); err != nil {
		return "", false
	}
	return scheme + next, true
}
