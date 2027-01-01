package localsource_test

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"

	tdb "tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
)

func openTestDB(t *testing.T) *sqlcgen.Queries {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	conn, err := tdb.Open(path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return sqlcgen.New(conn)
}

func writeCBZ(t *testing.T, path string, pageNames ...string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create cbz: %v", err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	for _, name := range pageNames {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create entry %q: %v", name, err)
		}
		if _, err := w.Write([]byte("fake-image-bytes-" + name)); err != nil {
			t.Fatalf("write entry %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close cbz: %v", err)
	}
}

func TestScanCBZChapter(t *testing.T) {
	q := openTestDB(t)
	mediaDir := t.TempDir()

	titleDir := filepath.Join(mediaDir, "local", "manga", "Solo Leveling")
	if err := os.MkdirAll(titleDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeCBZ(t, filepath.Join(titleDir, "Chapter 1.cbz"), "01.jpg", "02.jpg", "10.jpg")
	writeCBZ(t, filepath.Join(titleDir, "Chapter 2.cbz"), "01.jpg")

	s := localsource.New(q, mediaDir)
	ctx := context.Background()

	res, err := s.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if res.MediaTouched != 1 {
		t.Errorf("MediaTouched = %d, want 1", res.MediaTouched)
	}
	if res.ChaptersAdded != 2 {
		t.Errorf("ChaptersAdded = %d, want 2", res.ChaptersAdded)
	}
	if res.FilesLinked != 4 {
		t.Errorf("FilesLinked = %d, want 4", res.FilesLinked)
	}

	media, err := q.GetLocalMediaByExternalID(ctx, "local:manga/Solo Leveling")
	if err != nil {
		t.Fatalf("get media: %v", err)
	}

	chapters, err := q.ListChaptersByMedia(ctx, media.ID)
	if err != nil {
		t.Fatalf("list chapters: %v", err)
	}
	if len(chapters) != 2 {
		t.Fatalf("got %d chapters, want 2", len(chapters))
	}

	var ch1 sqlcgen.Chapter
	for _, c := range chapters {
		if c.Title.String == "Chapter 1" {
			ch1 = c
		}
	}
	if ch1.ID == 0 {
		t.Fatalf("Chapter 1 not found among: %+v", chapters)
	}

	pages, err := q.ListMangaPages(ctx, ch1.ID)
	if err != nil {
		t.Fatalf("list pages: %v", err)
	}
	if len(pages) != 3 {
		t.Fatalf("got %d pages for Chapter 1, want 3", len(pages))
	}
	// Pages are numbered 1..3 in natural sort order.
	for i, p := range pages {
		if p.PageNumber != int64(i+1) {
			t.Errorf("page[%d].PageNumber = %d, want %d", i, p.PageNumber, i+1)
		}
		archivePath, entryName, ok := localsource.ParseZipPagePath(p.LocalPath.String)
		if !ok {
			t.Fatalf("page[%d].LocalPath = %q is not a zip page path", i, p.LocalPath.String)
		}
		if archivePath != filepath.Join(titleDir, "Chapter 1.cbz") {
			t.Errorf("page[%d] archivePath = %q", i, archivePath)
		}
		if entryName == "" {
			t.Errorf("page[%d] entryName is empty", i)
		}
	}
}

func TestScanCBZRescanIsIdempotent(t *testing.T) {
	q := openTestDB(t)
	mediaDir := t.TempDir()

	titleDir := filepath.Join(mediaDir, "local", "manga", "Series")
	if err := os.MkdirAll(titleDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeCBZ(t, filepath.Join(titleDir, "Ch 1.cbz"), "01.jpg")

	s := localsource.New(q, mediaDir)
	ctx := context.Background()

	if _, err := s.Scan(ctx); err != nil {
		t.Fatalf("first scan: %v", err)
	}
	res, err := s.Scan(ctx)
	if err != nil {
		t.Fatalf("second scan: %v", err)
	}
	if res.ChaptersAdded != 0 {
		t.Errorf("second scan ChaptersAdded = %d, want 0 (already exists)", res.ChaptersAdded)
	}
	if res.FilesLinked != 0 {
		t.Errorf("second scan FilesLinked = %d, want 0 (unchanged title skipped)", res.FilesLinked)
	}
	if pages, _ := q.ListAllMangaPagePaths(ctx); len(pages) != 1 {
		t.Errorf("pages after rescan = %d, want 1", len(pages))
	}

	writeCBZ(t, filepath.Join(titleDir, "Ch 2.cbz"), "01.jpg")
	res, err = s.Scan(ctx)
	if err != nil {
		t.Fatalf("third scan: %v", err)
	}
	if res.ChaptersAdded != 1 {
		t.Errorf("third scan ChaptersAdded = %d, want 1 (new file picked up)", res.ChaptersAdded)
	}
}

func TestScanCBZPruneOnDelete(t *testing.T) {
	q := openTestDB(t)
	mediaDir := t.TempDir()

	titleDir := filepath.Join(mediaDir, "local", "manga", "Series")
	if err := os.MkdirAll(titleDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cbzPath := filepath.Join(titleDir, "Ch 1.cbz")
	writeCBZ(t, cbzPath, "01.jpg", "02.jpg")

	s := localsource.New(q, mediaDir)
	ctx := context.Background()
	if _, err := s.Scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	// Deleting the archive prunes its now-orphaned page rows.
	if err := os.Remove(cbzPath); err != nil {
		t.Fatalf("remove: %v", err)
	}

	res, err := s.Scan(ctx)
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if res.RowsPruned < 1 {
		t.Errorf("RowsPruned = %d, want >= 1", res.RowsPruned)
	}
}

func TestScanSkipsCorruptArchive(t *testing.T) {
	q := openTestDB(t)
	mediaDir := t.TempDir()

	broken := filepath.Join(mediaDir, "local", "manga", "A Broken")
	fine := filepath.Join(mediaDir, "local", "manga", "B Fine")
	for _, d := range []string{broken, fine} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(broken, "Chapter 1.cbz"), []byte("not a zip"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	writeCBZ(t, filepath.Join(broken, "Chapter 2.cbz"), "01.jpg")
	writeCBZ(t, filepath.Join(fine, "Chapter 1.cbz"), "01.jpg", "02.jpg")

	res, err := localsource.New(q, mediaDir).Scan(context.Background())
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if res.MediaTouched != 2 || res.ChaptersAdded != 2 || res.FilesLinked != 3 {
		t.Errorf("got %+v, want 2 media, 2 chapters, 3 files", res)
	}
}

func TestScanEpubNumbersChaptersBySpine(t *testing.T) {
	q := openTestDB(t)
	mediaDir := t.TempDir()
	titleDir := filepath.Join(mediaDir, "local", "novels", "Botchan")
	if err := os.MkdirAll(titleDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	entries := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf": `<package><manifest>` +
			`<item id="a" href="5247433_8868-h-1.xhtml"/><item id="b" href="5247433_8868-h-2.xhtml"/><item id="c" href="5247433_8868-h-3.xhtml"/>` +
			`</manifest><spine><itemref idref="a"/><itemref idref="b"/><itemref idref="c"/></spine></package>`,
		"OEBPS/5247433_8868-h-1.xhtml": `<html><head><title>CHAPTER I</title></head></html>`,
		"OEBPS/5247433_8868-h-2.xhtml": `<html><head><title>CHAPTER II</title></head></html>`,
		"OEBPS/5247433_8868-h-3.xhtml": `<html><head><title>CHAPTER III</title></head></html>`,
	}
	f, err := os.Create(filepath.Join(titleDir, "Botchan.epub"))
	if err != nil {
		t.Fatalf("create epub: %v", err)
	}
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create entry %q: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write entry %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close epub: %v", err)
	}
	f.Close()

	ctx := context.Background()
	if _, err := localsource.New(q, mediaDir).Scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}
	media, err := q.GetLocalMediaByExternalID(ctx, "local:novels/Botchan")
	if err != nil {
		t.Fatalf("get media: %v", err)
	}
	chapters, err := q.ListChaptersByMedia(ctx, media.ID)
	if err != nil {
		t.Fatalf("list chapters: %v", err)
	}
	want := map[string]float64{"CHAPTER I": 1, "CHAPTER II": 2, "CHAPTER III": 3}
	if len(chapters) != len(want) {
		t.Fatalf("got %d chapters, want %d", len(chapters), len(want))
	}
	for _, c := range chapters {
		if n, ok := want[c.Title.String]; !ok || c.Number.Float64 != n {
			t.Errorf("%q has number %v, want %v", c.Title.String, c.Number.Float64, n)
		}
	}
}
