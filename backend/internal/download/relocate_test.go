package download

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRelocateMigrates(t *testing.T) {
	tmp := t.TempDir()
	oldRoot := filepath.Join(tmp, "old")
	newRoot := filepath.Join(tmp, "new")

	dlA := filepath.Join(oldRoot, "manga", "ExtA", "TitleA", "Ch1", "1.jpg")
	dlB := filepath.Join(oldRoot, "manga", "ExtA", "TitleA", "Ch1", "2.jpg")
	localFile := filepath.Join(oldRoot, "local", "manga", "HandAdded", "Ch1", "1.jpg")
	writeFile(t, dlA, "aaa")
	writeFile(t, dlB, "bbbb")
	writeFile(t, localFile, "keepme")

	conn, err := db.Open(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`
		INSERT INTO media (id, external_id, content_type, title) VALUES (1, 'ext:a', 'manga', 'TitleA');
		INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id) VALUES (10, 1, 1, 'ch1'), (11, 1, 1, 'local-ch1');
		INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES
			(10, 1, ?), (10, 2, ?), (11, 1, ?);
	`, dlA, dlB, localFile); err != nil {
		t.Fatal(err)
	}
	q := sqlcgen.New(conn)

	m := &Manager{q: q, mediaDir: oldRoot, downloadsDir: oldRoot}

	res, err := m.Relocate(context.Background(), newRoot, RelocateOptions{Migrate: true})
	if err != nil {
		t.Fatalf("relocate: %v", err)
	}
	if res.MovedFiles != 2 || res.MovedBytes != 7 {
		t.Fatalf("moved %d files / %d bytes, want 2 / 7", res.MovedFiles, res.MovedBytes)
	}

	newA := filepath.Join(newRoot, "manga", "ExtA", "TitleA", "Ch1", "1.jpg")
	if b, err := os.ReadFile(newA); err != nil || string(b) != "aaa" {
		t.Fatalf("new file A: %q err=%v", b, err)
	}
	if _, err := os.Stat(filepath.Join(oldRoot, "manga")); !os.IsNotExist(err) {
		t.Fatalf("old manga/ still present: %v", err)
	}
	if b, err := os.ReadFile(localFile); err != nil || string(b) != "keepme" {
		t.Fatalf("local-source file was touched: %q err=%v", b, err)
	}

	pages, _ := q.ListAllMangaPagePaths(context.Background())
	for _, p := range pages {
		switch {
		case p.ChapterID == 10 && p.PageNumber == 1 && p.LocalPath.String != newA:
			t.Fatalf("download page path = %q, want %q", p.LocalPath.String, newA)
		case p.ChapterID == 11 && p.LocalPath.String != localFile:
			t.Fatalf("local-source row was rewritten: %q", p.LocalPath.String)
		}
	}
}

func TestRelocateNoMigrateJustSwitches(t *testing.T) {
	tmp := t.TempDir()
	oldRoot := filepath.Join(tmp, "old")
	newRoot := filepath.Join(tmp, "new")
	old := filepath.Join(oldRoot, "manga", "x", "y", "z", "1.jpg")
	writeFile(t, old, "data")

	conn, err := db.Open(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlcgen.New(conn)
	m := &Manager{q: q, mediaDir: oldRoot, downloadsDir: oldRoot}

	res, err := m.Relocate(context.Background(), newRoot, RelocateOptions{})
	if err != nil {
		t.Fatalf("relocate: %v", err)
	}
	if res.MovedFiles != 0 {
		t.Fatalf("no-migrate moved %d files", res.MovedFiles)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("no-migrate removed old file: %v", err)
	}
	if m.DownloadsDir() == newRoot {
		t.Fatal("Relocate must not switch dir itself; the resolver does that via config hook")
	}
}

func TestRelocateRejectsNested(t *testing.T) {
	tmp := t.TempDir()
	m := &Manager{mediaDir: tmp, downloadsDir: filepath.Join(tmp, "dl")}
	if _, err := m.Relocate(context.Background(), filepath.Join(tmp, "dl", "inner"), RelocateOptions{}); err == nil {
		t.Fatal("expected rejection of nested path")
	}
}

func TestRelocateToSameFolderByAnotherPathKeepsDownloads(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "dl")
	page := filepath.Join(root, "manga", "ExtA", "TitleA", "Ch1", "1.jpg")
	writeFile(t, page, "aaa")
	alias := filepath.Join(tmp, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	conn, err := db.Open(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	m := &Manager{q: sqlcgen.New(conn), mediaDir: root, downloadsDir: root}

	if _, err := m.Relocate(context.Background(), alias, RelocateOptions{Migrate: true}); err != nil {
		t.Fatalf("relocate: %v", err)
	}
	if b, err := os.ReadFile(page); err != nil || string(b) != "aaa" {
		t.Fatalf("downloads deleted by relocating onto the same folder: %q %v", b, err)
	}
	if _, err := m.Relocate(context.Background(), filepath.Join(alias, "inner"), RelocateOptions{Migrate: true}); err == nil {
		t.Fatal("expected a path nested through a symlink to be rejected")
	}
}

// A chapter finishing during a move used to land in the old folder after it
// had been copied, and was then deleted with it. The move now interrupts and
// requeues running jobs, keeps new ones from starting, and reports progress.
func TestRelocateHoldsTheQueue(t *testing.T) {
	tmp := t.TempDir()
	oldRoot := filepath.Join(tmp, "old")
	newRoot := filepath.Join(tmp, "new")
	page := filepath.Join(oldRoot, "manga", "ExtA", "TitleA", "Ch1", "1.jpg")
	writeFile(t, page, "aaa")

	conn, err := db.Open(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	mustExec(t, conn, `
		INSERT INTO media (id, external_id, content_type, title) VALUES (1, 'ext:a', 'manga', 'TitleA');
		INSERT INTO media_sources (id, media_id, kind, extension_id, package_name, external_id) SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END, m.extension_id, COALESCE((SELECT e.package_name FROM extensions e WHERE e.id = m.extension_id), ''), m.external_id FROM media m WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id); INSERT INTO chapters (id, media_id, source_id, external_id) VALUES (10, 1, 1, 'ch1'), (11, 1, 1, 'ch2');
		INSERT INTO manga_pages (chapter_id, page_number, local_path) VALUES (10, 1, ?);
		INSERT INTO downloads (id, chapter_id, status, position) VALUES (1, 11, 'downloading', 1);
	`, page)

	m := New(sqlcgen.New(conn), nil, oldRoot, oldRoot, "loose")
	m.SetDB(conn)
	cancelled := false
	run := &runningJob{cancel: func() { cancelled = true }, done: make(chan struct{})}
	m.running[11] = run

	var phases []RelocatePhase
	var heldDuringCommit bool
	res, err := m.Relocate(context.Background(), newRoot, RelocateOptions{
		Migrate: true,
		Progress: func(p RelocateProgress) {
			if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
				phases = append(phases, p.Phase)
			}
		},
		Commit: func(string) error {
			m.runningMu.Lock()
			heldDuringCommit = m.moving
			m.runningMu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !cancelled || !run.requeue {
		t.Fatal("the running job wasn't interrupted for requeueing")
	}
	if !heldDuringCommit {
		t.Fatal("downloads resumed before the new folder was committed")
	}
	if m.moving {
		t.Fatal("the queue is still held after the move")
	}
	var status string
	if err := conn.QueryRow(`SELECT status FROM downloads WHERE id = 1`).Scan(&status); err != nil || status != "queued" {
		t.Fatalf("interrupted job status = %q (%v), want queued", status, err)
	}
	want := []RelocatePhase{PhasePreparing, PhaseCopying, PhaseUpdating, PhaseCleaning}
	if fmt.Sprint(phases) != fmt.Sprint(want) {
		t.Fatalf("phases = %v, want %v", phases, want)
	}
	if res.MovedFiles != 1 {
		t.Fatalf("moved %d files, want 1", res.MovedFiles)
	}
	var got string
	if err := conn.QueryRow(`SELECT local_path FROM manga_pages WHERE chapter_id = 10`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(newRoot, "manga", "ExtA", "TitleA", "Ch1", "1.jpg") {
		t.Fatalf("page path = %q", got)
	}
}

// A failed copy must leave the old folder and the database as they were.
func TestRelocateFailedCopyKeepsEverything(t *testing.T) {
	tmp := t.TempDir()
	oldRoot := filepath.Join(tmp, "old")
	page := filepath.Join(oldRoot, "manga", "ExtA", "TitleA", "Ch1", "1.jpg")
	writeFile(t, page, "aaa")
	conn, err := db.Open(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	m := New(sqlcgen.New(conn), nil, oldRoot, oldRoot, "loose")
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the copy fails at once
	if _, err := m.Relocate(ctx, filepath.Join(tmp, "new"), RelocateOptions{Migrate: true}); err == nil {
		t.Fatal("expected the cancelled move to fail")
	}
	if _, err := os.Stat(page); err != nil {
		t.Fatalf("old file removed after a failed move: %v", err)
	}
	if m.moving {
		t.Fatal("the queue is still held after a failed move")
	}
}
