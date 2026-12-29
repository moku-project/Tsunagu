package mokusync

import (
	"context"
	"strings"
	"testing"

	"tsunagu/backend/internal/titles"
)

func (n *node) scalar(q string, args ...any) int64 {
	n.t.Helper()
	var v int64
	if err := n.db.QueryRowContext(n.ctx, q, args...).Scan(&v); err != nil {
		n.t.Fatalf("%s: %v", q, err)
	}
	return v
}

// attachSource gives title m a second source, as adding one in the app does.
func (n *node) attachSource(m int, pkg, externalID string) {
	n.exec(`INSERT INTO media_sources (media_id, package_name, external_id, priority)
		SELECT id, ?, ?, 1 FROM media WHERE external_id = ?`, pkg, externalID, mediaExt(m))
}

func TestAddedSourceReachesTheOtherDevice(t *testing.T) {
	a := newNode(t, "a", nil)
	b := newNode(t, "b", nil)
	a.attachSource(0, "other.source", "/elsewhere/0")
	a.capture()
	a.syncWith(b)

	if n := b.scalar(`SELECT COUNT(*) FROM media_sources s JOIN media m ON m.id = s.media_id
		WHERE m.external_id = ? AND s.package_name = 'other.source' AND s.external_id = '/elsewhere/0'`, mediaExt(0)); n != 1 {
		t.Fatal("the source added on a isn't on b's title")
	}

	// Removing it on b takes it off a too.
	b.wall += 10
	b.exec(`DELETE FROM media_sources WHERE package_name = 'other.source'`)
	b.capture()
	b.syncWith(a)
	if n := a.scalar(`SELECT COUNT(*) FROM media_sources WHERE package_name = 'other.source'`); n != 0 {
		t.Fatal("the source removed on b is still on a")
	}
}

func TestAddedSourceMergesTheOtherDevicesCopy(t *testing.T) {
	a := newNode(t, "a", nil)
	b := newNode(t, "b", nil)
	// b read the same work on another source, as a title of its own.
	b.exec(`INSERT INTO extensions (repository_id, package_name, name, version, content_type, lang, apk_url, installed)
		VALUES (1, 'other.source', 'Other', '1', 'manga', 'en', 'o.apk', 1)`)
	b.exec(`INSERT INTO media (extension_id, external_id, content_type, title, sync_key, added_at)
		VALUES (2, '/elsewhere/0', 'manga', 'Title 0 elsewhere', 'other.source' || char(31) || '/elsewhere/0', CURRENT_TIMESTAMP)`)
	b.exec(`INSERT INTO media_sources (media_id, extension_id, package_name, external_id)
		SELECT id, 2, 'other.source', external_id FROM media WHERE external_id = '/elsewhere/0'`)
	b.exec(`INSERT INTO chapters (media_id, source_id, external_id, number)
		SELECT media_id, id, '/elsewhere/0/c9', 9 FROM media_sources WHERE external_id = '/elsewhere/0'`)
	before := b.scalar(`SELECT COUNT(*) FROM media`)

	a.attachSource(0, "other.source", "/elsewhere/0")
	a.capture()
	a.syncWith(b)

	if n := b.scalar(`SELECT COUNT(*) FROM media`); n != before-1 {
		t.Fatalf("b has %d titles, want %d: its copy wasn't merged", n, before-1)
	}
	if n := b.scalar(`SELECT COUNT(*) FROM chapters c JOIN media m ON m.id = c.media_id
		WHERE m.external_id = ? AND c.external_id = '/elsewhere/0/c9'`, mediaExt(0)); n != 1 {
		t.Fatal("the merged copy's chapters aren't on the title")
	}
	// Changes still sent under the merged copy's key land on the title.
	if id, ok, err := resolveMedia(b.ctx, b.db, "other.source"+KeySep+"/elsewhere/0"); err != nil || !ok ||
		id != b.scalar(`SELECT id FROM media WHERE external_id = ?`, mediaExt(0)) {
		t.Fatalf("merged key resolves to %d %v %v", id, ok, err)
	}
}

func TestSourceOrderReachesTheOtherDevice(t *testing.T) {
	a := newNode(t, "a", nil)
	b := newNode(t, "b", nil)
	a.attachSource(1, "other.source", "/elsewhere/1")
	a.capture()
	a.syncWith(b)
	// a makes the new source the active one.
	a.wall += 10
	a.exec(`UPDATE media_sources SET priority = 5 WHERE package_name = 'example.source' AND external_id = ?`, mediaExt(1))
	a.exec(`UPDATE media_sources SET priority = 0 WHERE package_name = 'other.source'`)
	a.exec(`UPDATE media_sources SET priority = 1 WHERE package_name = 'example.source' AND external_id = ?`, mediaExt(1))
	a.capture()
	a.syncWith(b)
	var pkg string
	if err := b.db.QueryRowContext(b.ctx, `SELECT s.package_name FROM media_sources s JOIN media m ON m.id = s.media_id
		WHERE m.sync_key = ? ORDER BY s.priority LIMIT 1`, mediaKey(1)).Scan(&pkg); err != nil {
		t.Fatal(err)
	}
	if pkg != "other.source" {
		t.Fatalf("b's active source is %s, want other.source", pkg)
	}
}

// A source another device switched to arrives without chapters; the resolver fetches them so the title's
// chapter list isn't left empty here.
func TestSwitchedToSourceGetsItsChaptersFetched(t *testing.T) {
	a := newNode(t, "a", []int{0})
	b := newNode(t, "b", []int{0})
	a.setInLibrary(0, true)
	a.syncWith(b)

	// On a, title 0 gains a second source and switches to it.
	a.exec(`INSERT INTO media_sources (media_id, extension_id, package_name, external_id, priority)
		SELECT media_id, 1, 'example.source', ?, 1 FROM media_sources WHERE external_id = ?`, mediaExt(7), mediaExt(0))
	if err := titles.OrderTx(a.ctx, a.db, a.mediaID(0), []string{"example.source" + KeySep + mediaExt(7)}); err != nil {
		t.Fatal(err)
	}
	a.syncWith(b)
	var active string
	if err := b.db.QueryRowContext(b.ctx, `SELECT external_id FROM media_sources WHERE priority = 0 AND media_id = ?`, b.mediaID(0)).Scan(&active); err != nil || active != mediaExt(7) {
		t.Fatalf("b's active source %q (%v), want %s", active, err, mediaExt(7))
	}

	r := &fakeResolver{n: b}
	if _, err := b.e.ResolveMissing(b.ctx, r); err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.calls, ",") != "example.source "+mediaExt(7) {
		t.Fatalf("resolver calls %v, want the switched-to source", r.calls)
	}
}

// A merge and then a split on one device: the other device ends with both titles again, and the split
// title keeps its chapters and their progress rather than losing them with a removal.
func TestASplitOnOneDeviceSplitsOnTheOther(t *testing.T) {
	a := newNode(t, "a", []int{0, 1})
	b := newNode(t, "b", []int{0, 1})
	a.setInLibrary(0, true)
	a.setInLibrary(1, true)
	a.setRead(1, 2, true)
	a.syncWith(b)

	if err := titles.MergeTx(a.ctx, a.db, a.mediaID(0), a.mediaID(1)); err != nil {
		t.Fatal(err)
	}
	a.syncWith(b)
	if n := b.scalar(`SELECT COUNT(*) FROM media WHERE added_at IS NOT NULL`); n != 1 {
		t.Fatalf("b has %d library titles after the merge, want 1", n)
	}

	var src int64
	if err := a.db.QueryRowContext(a.ctx, `SELECT id FROM media_sources WHERE external_id = ?`, mediaExt(1)).Scan(&src); err != nil {
		t.Fatal(err)
	}
	if _, err := titles.SplitTx(a.ctx, a.db, src); err != nil {
		t.Fatal(err)
	}
	a.syncWith(b)

	if n := b.scalar(`SELECT COUNT(*) FROM media WHERE added_at IS NOT NULL`); n != 2 {
		t.Fatalf("b has %d library titles after the split, want 2", n)
	}
	var owner, mergedInto int64
	if err := b.db.QueryRowContext(b.ctx, `SELECT media_id FROM media_sources WHERE external_id = ?`, mediaExt(1)).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	mergedInto = b.mediaID(0)
	if owner == mergedInto {
		t.Fatal("b left the split source on the merged title")
	}
	if read, _, _ := b.chapterRow(1, 2); !read {
		t.Fatal("the split title's read chapter was lost on b")
	}
}

type rankLog struct{ ids map[int64]bool }

func (r *rankLog) RecomputeMedia(_ context.Context, id int64) error {
	r.ids[id] = true
	return nil
}

// What a title's sources carry decides whether the content filter hides it, so a merge or split that
// arrives from another device ranks the titles it touched again.
func TestTitlesAnotherDeviceRegroupedAreRankedAgain(t *testing.T) {
	a := newNode(t, "a", []int{0, 1})
	b := newNode(t, "b", []int{0, 1})
	a.setInLibrary(0, true)
	a.setInLibrary(1, true)
	a.syncWith(b)
	ranked := &rankLog{ids: map[int64]bool{}}
	b.e.SetRecomputer(ranked)

	if err := titles.MergeTx(a.ctx, a.db, a.mediaID(0), a.mediaID(1)); err != nil {
		t.Fatal(err)
	}
	a.syncWith(b)
	if !ranked.ids[b.mediaID(0)] {
		t.Fatalf("b didn't rank the title it merged into: ranked %v", ranked.ids)
	}

	ranked.ids = map[int64]bool{}
	var src int64
	if err := a.db.QueryRowContext(a.ctx, `SELECT id FROM media_sources WHERE external_id = ?`, mediaExt(1)).Scan(&src); err != nil {
		t.Fatal(err)
	}
	if _, err := titles.SplitTx(a.ctx, a.db, src); err != nil {
		t.Fatal(err)
	}
	a.syncWith(b)
	split := b.scalar(`SELECT media_id FROM media_sources WHERE external_id = ?`, mediaExt(1))
	if !ranked.ids[split] || !ranked.ids[b.mediaID(0)] {
		t.Fatalf("b ranked %v after the split, want both %d and %d", ranked.ids, split, b.mediaID(0))
	}
}
