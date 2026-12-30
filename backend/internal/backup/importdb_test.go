package backup_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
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
	b.Sources = []*mihonpb.BackupSource{{Name: "Elsewhere Scans (EN)", SourceId: 999}}

	res, err := backup.ImportDB(ctx, conn, b)
	if err != nil {
		t.Fatal(err)
	}
	if res.MangaImported != titles || res.MangaSkipped != 1 || res.CategoriesImported != 1 || len(res.Warnings) != 1 {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Warnings[0], "Elsewhere Scans (EN)") {
		t.Fatalf("warning %q doesn't name the missing source", res.Warnings[0])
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

// Entries from two languages of one extension restore apart even under the same URL.
func TestImportRestoresEveryLanguageOfAnExtension(t *testing.T) {
	ctx := context.Background()
	conn, err := tdb.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlcgen.New(conn)
	base := mustCreateExtension(t, q, "com.example.multi", 42)
	if err := q.UpsertExtensionLanguage(ctx, sqlcgen.UpsertExtensionLanguageParams{
		PackageName: "com.example.multi#43", ContentType: "manga", Lang: "ja", SourceID: 43, ExtensionID: base.ID,
	}); err != nil {
		t.Fatal(err)
	}
	b := &mihonpb.Backup{Manga: []*mihonpb.BackupManga{
		{Source: 42, Url: "/manga/1", Title: "One"},
		{Source: 43, Url: "/manga/1", Title: "One (ja)"},
	}}
	res, err := backup.ImportDB(ctx, conn, b)
	if err != nil {
		t.Fatal(err)
	}
	if res.MangaImported != 2 || res.MangaSkipped != 0 {
		t.Fatalf("result = %+v, want both entries restored", res)
	}
	var titles int
	if err := conn.QueryRow(`SELECT COUNT(DISTINCT media_id) FROM media_sources WHERE package_name LIKE 'com.example.multi%'`).Scan(&titles); err != nil {
		t.Fatal(err)
	}
	if titles != 2 {
		t.Errorf("restored into %d titles, want 2", titles)
	}
	if ja, err := q.GetExtensionByPackageName(ctx, "com.example.multi#43"); err != nil || !ja.Enabled {
		t.Errorf("the Japanese source after the import: enabled=%v %v, want on", ja.Enabled, err)
	}
}
