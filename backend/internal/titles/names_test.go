package titles_test

import (
	"errors"
	"reflect"
	"sort"
	"testing"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titlematch"
	"tsunagu/backend/internal/titles"
)

// names lists a title's recorded names, sorted.
func (f *fixture) names(mediaID int64) []string {
	f.t.Helper()
	rows, err := f.q.ListTitleNames(f.ctx, mediaID)
	if err != nil {
		f.t.Fatal(err)
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Name
	}
	sort.Strings(out)
	return out
}

func (f *fixture) link(mediaID int64, anilistID string) {
	f.t.Helper()
	if _, err := f.q.UpsertMetadataLink(f.ctx, sqlcgen.UpsertMetadataLinkParams{
		MediaID: mediaID, Provider: "anilist", ProviderID: anilistID, Confidence: 1,
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) inLibrary(ids ...int64) {
	for _, id := range ids {
		f.exec(`UPDATE media SET added_at = CURRENT_TIMESTAMP WHERE id = ?`, id)
	}
}

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

func TestEverySourceNameIsRecorded(t *testing.T) {
	f := newFixture(t)
	m, a := f.title("src.a", "/a", "Solo Leveling")
	if _, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "Na Honjaman Level Up"), false); err != nil {
		t.Fatal(err)
	}
	same(t, "after attach", f.names(m.ID), []string{"Na Honjaman Level Up", "Solo Leveling"})

	// A source renaming its entry replaces that source's name, not the other's.
	if _, _, err := f.store.ForSource(f.ctx, f.listing("src.a", "/a", "Solo Leveling (Webtoon)")); err != nil {
		t.Fatal(err)
	}
	same(t, "after rename", f.names(m.ID), []string{"Na Honjaman Level Up", "Solo Leveling (Webtoon)"})

	// The name goes with its source when it is removed.
	if _, err := f.store.Remove(f.ctx, a.ID, nil); err != nil {
		t.Fatal(err)
	}
	same(t, "after remove", f.names(m.ID), []string{"Na Honjaman Level Up"})
}

func TestSplitTakesItsSourcesNameAlong(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "Tower of God")
	b, err := f.store.Attach(f.ctx, m.ID, f.listing("src.b", "/b", "Tower of God: Urek"), false)
	if err != nil {
		t.Fatal(err)
	}
	split, err := f.store.Split(f.ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "original", f.names(m.ID), []string{"Tower of God"})
	same(t, "split", f.names(split.ID), []string{"Tower of God: Urek"})
}

func TestMergeKeepsBothSidesNames(t *testing.T) {
	f := newFixture(t)
	into, _ := f.title("src.a", "/a", "Attack on Titan")
	from, _ := f.title("src.b", "/b", "Shingeki no Kyojin")
	f.link(into.ID, "16498")
	f.link(from.ID, "16498")
	if err := titles.SetMetadataNames(f.ctx, f.q, into.ID, "anilist", []titlematch.Name{{Text: "進撃の巨人", Kind: "native"}}); err != nil {
		t.Fatal(err)
	}
	if err := titles.SetMetadataNames(f.ctx, f.q, from.ID, "anilist", []titlematch.Name{{Text: "AoT", Kind: "synonym"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Merge(f.ctx, into.ID, from.ID, false); err != nil {
		t.Fatal(err)
	}
	// into's match wins, so from's match's names go with it; both sources' names stay.
	same(t, "merged", f.names(into.ID), []string{"Attack on Titan", "Shingeki no Kyojin", "進撃の巨人"})
}

func TestSetMetadataNamesReplacesTheProvidersNames(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "Frieren")
	set := func(names ...string) {
		var ns []titlematch.Name
		for _, n := range names {
			ns = append(ns, titlematch.Name{Text: n})
		}
		if err := titles.SetMetadataNames(f.ctx, f.q, m.ID, "anilist", ns); err != nil {
			t.Fatal(err)
		}
	}
	set("Sousou no Frieren", "Frieren: Beyond Journey's End", "Sousou no Frieren")
	same(t, "first", f.names(m.ID), []string{"Frieren", "Frieren: Beyond Journey's End", "Sousou no Frieren"})
	set("葬送のフリーレン")
	same(t, "replaced", f.names(m.ID), []string{"Frieren", "葬送のフリーレン"})
	if err := titles.ClearMetadataNames(f.ctx, f.q, m.ID, "anilist"); err != nil {
		t.Fatal(err)
	}
	same(t, "cleared", f.names(m.ID), []string{"Frieren"})
}

func TestMergeRefusesDifferentWorksUnlessForced(t *testing.T) {
	f := newFixture(t)
	into, _ := f.title("src.a", "/a", "Berserk")
	from, _ := f.title("src.b", "/b", "Berserk of Gluttony")
	f.link(into.ID, "30002")
	f.link(from.ID, "108556")

	if err := f.store.Merge(f.ctx, into.ID, from.ID, false); !errors.Is(err, titles.ErrDifferentWorks) {
		t.Fatalf("merge of different works: %v", err)
	}
	if _, err := f.store.Attach(f.ctx, into.ID, f.listing("src.b", "/b", "Berserk of Gluttony"), false); !errors.Is(err, titles.ErrDifferentWorks) {
		t.Fatalf("attach bringing a different work along: %v", err)
	}
	if n := f.int(`SELECT COUNT(*) FROM media WHERE id = ?`, from.ID); n != 1 {
		t.Fatal("a refused merge deleted the title")
	}
	if err := f.store.Merge(f.ctx, into.ID, from.ID, true); err != nil {
		t.Fatalf("forced merge: %v", err)
	}
}

func TestDuplicates(t *testing.T) {
	f := newFixture(t)
	aot, _ := f.title("src.a", "/a", "Attack on Titan")
	linked, _ := f.title("src.b", "/b", "Shingeki no Kyojin")
	near, _ := f.title("src.c", "/c", "Attack on Titan!")
	sequel, _ := f.title("src.a", "/s2", "Attack on Titan Season 2")
	other, _ := f.title("src.b", "/x", "Attack on Titans")
	notLibrary, _ := f.title("src.c", "/n", "Attack on Titan")
	f.inLibrary(aot.ID, linked.ID, near.ID, sequel.ID, other.ID)
	f.link(aot.ID, "16498")
	f.link(linked.ID, "16498")
	f.link(other.ID, "99999")
	_ = notLibrary

	found, err := titles.Duplicates(f.ctx, f.q, aot.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]titles.Duplicate{}
	for _, d := range found {
		got[d.MediaID] = d
	}
	if len(found) != 2 || !got[linked.ID].Certain || got[near.ID].Score != 1 || found[0].MediaID != linked.ID {
		t.Fatalf("duplicates of %d: %+v (want %d certain first, then %d)", aot.ID, found, linked.ID, near.ID)
	}

	if err := titles.DismissDuplicate(f.ctx, f.q, near.ID, aot.ID); err != nil {
		t.Fatal(err)
	}
	found, err = titles.Duplicates(f.ctx, f.q, aot.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].MediaID != linked.ID {
		t.Fatalf("after dismissing: %+v", found)
	}

	pairs, err := titles.LibraryDuplicates(f.ctx, f.q, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 1 || !pairs[0].Certain || pairs[0].A != aot.ID || pairs[0].B != linked.ID {
		t.Fatalf("library pairs: %+v", pairs)
	}
}

func TestBackfillNames(t *testing.T) {
	f := newFixture(t)
	m, _ := f.title("src.a", "/a", "Vinland Saga")
	f.exec(`DELETE FROM media_titles`)
	n, err := titles.BackfillNames(f.ctx, f.db)
	if err != nil || n != 1 {
		t.Fatalf("backfill: %d, %v", n, err)
	}
	same(t, "backfilled", f.names(m.ID), []string{"Vinland Saga"})
	if n, err := titles.BackfillNames(f.ctx, f.db); err != nil || n != 0 {
		t.Fatalf("second backfill: %d, %v", n, err)
	}
}
