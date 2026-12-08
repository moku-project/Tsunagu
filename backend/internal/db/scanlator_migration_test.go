package db

import (
	"path/filepath"
	"testing"
)

func TestMadeUpScanlatorLabelsAreCleared(t *testing.T) {
	db := openAt(t, filepath.Join(t.TempDir(), "t.db"), "0027_title_names.sql")
	mustExec(t, db, `INSERT INTO media (id, extension_name, external_id, content_type, title) VALUES (1, 'A', '/t', 'manga', 'T')`)
	mustExec(t, db, `INSERT INTO media_sources (id, media_id, package_name, external_id, priority) VALUES (1, 1, 'a', '/t', 0)`)
	mustExec(t, db, `INSERT INTO chapters (id, media_id, source_id, external_id, number, scanlator) VALUES
		(1, 1, 1, '/c1a', 1, '1'), (2, 1, 1, '/c1b', 1, '2'), (3, 1, 1, '/c2', 2, 'Group A'), (4, 1, 1, '/c3', 3, '')`)

	if err := migrate(db); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[int]string{1: "", 2: "", 3: "Group A", 4: ""} {
		if got := scalar[string](t, db, `SELECT scanlator FROM chapters WHERE id = ?`, id); got != want {
			t.Errorf("chapter %d scanlator = %q, want %q", id, got, want)
		}
	}
}
