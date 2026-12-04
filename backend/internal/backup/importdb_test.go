package backup_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/backup"
	"tsunagu/backend/internal/backup/mihonpb"
	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

// The import used to write row by row on the request's context: slow, and a
// dropped request left titles half imported. ImportDB commits in batches.
func TestImportDBInBatches(t *testing.T) {
	ctx := context.Background()
	conn, err := tdb.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlcgen.New(conn)
	mustCreateExtension(t, q, "com.example.test", 42)

	b := &mihonpb.Backup{Categories: []*mihonpb.BackupCategory{{Name: "Reading"}}}
	const titles = 60 // more than two batches
	for i := 0; i < titles; i++ {
		b.Manga = append(b.Manga, &mihonpb.BackupManga{
			Source:     42,
			Url:        fmt.Sprintf("/manga/%d", i),
			Title:      fmt.Sprintf("Title %d", i),
			Categories: []int64{0},
			Chapters: []*mihonpb.BackupChapter{
				{Url: fmt.Sprintf("/c/%d/1", i), Name: "One", ChapterNumber: 1, Read: true},
				{Url: fmt.Sprintf("/c/%d/2", i), Name: "Two", ChapterNumber: 2},
			},
		})
	}
	b.Manga = append(b.Manga, &mihonpb.BackupManga{Source: 999, Url: "/x", Title: "Elsewhere"})

	res, err := backup.ImportDB(ctx, conn, b)
	if err != nil {
		t.Fatal(err)
	}
	if res.MangaImported != titles || res.MangaSkipped != 1 || res.CategoriesImported != 1 || len(res.Warnings) != 1 {
		t.Fatalf("result = %+v", res)
	}
	var chapters, read int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM chapters`).Scan(&chapters); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM reading_progress WHERE completed = 1`).Scan(&read); err != nil {
		t.Fatal(err)
	}
	if chapters != 2*titles || read != titles {
		t.Fatalf("chapters = %d, read = %d; want %d, %d", chapters, read, 2*titles, titles)
	}

	// Importing again changes nothing and still succeeds.
	again, err := backup.ImportDB(ctx, conn, b)
	if err != nil || again.MangaImported != titles || again.CategoriesImported != 0 {
		t.Fatalf("second import = %+v, %v", again, err)
	}
}
