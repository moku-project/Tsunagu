package mokusync

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

type heardMatches struct{ got []string }

func (h *heardMatches) MatchDecided(_ context.Context, mediaID int64, provider string) {
	h.got = append(h.got, fmt.Sprintf("%d %s", mediaID, provider))
}

func (n *node) anilistMatch(m int) string {
	n.t.Helper()
	var s string
	if err := n.db.QueryRowContext(n.ctx, `SELECT
		COALESCE((SELECT provider_id || ' locked=' || locked FROM metadata_links WHERE media_id = ?1 AND provider = 'anilist'), 'none')
		|| CASE WHEN EXISTS (SELECT 1 FROM metadata_dismissed WHERE media_id = ?1 AND provider = 'anilist') THEN ' dismissed' ELSE '' END`,
		n.mediaID(m)).Scan(&s); err != nil {
		n.t.Fatal(err)
	}
	return s
}

func TestMatchesPickedByHandAndUnlinksReachOtherDevices(t *testing.T) {
	a := newNode(t, "a", nil)
	b := newNode(t, "b", []int{5, 4, 3, 2, 1, 0})
	heard := &heardMatches{}
	b.e.SetMatcher(heard)
	step := func(name, want string, decided bool) {
		t.Helper()
		a.capture()
		a.syncWith(b)
		if got := b.anilistMatch(1); got != want {
			t.Errorf("%s: other device has %q, want %q", name, got, want)
		}
		if got := slices.Contains(heard.got, fmt.Sprintf("%d anilist", b.mediaID(1))); got != decided {
			t.Errorf("%s: matcher told %v, want %v", name, got, decided)
		}
		if n := b.capture(); n != 0 {
			t.Errorf("%s: the other device sent %d ops back", name, n)
		}
		heard.got = nil
	}

	a.exec(`INSERT INTO metadata_links (media_id, provider, provider_id, confidence, locked) VALUES (?, 'anilist', '7', 0.9, 0)`, a.mediaID(1))
	step("automatic match", "none", false)

	a.exec(`UPDATE metadata_links SET provider_id = '8', locked = 1 WHERE media_id = ? AND provider = 'anilist'`, a.mediaID(1))
	step("picked by hand", "8 locked=1", true)

	a.exec(`DELETE FROM metadata_links WHERE media_id = ? AND provider = 'anilist'`, a.mediaID(1))
	a.exec(`INSERT INTO metadata_dismissed (media_id, provider) VALUES (?, 'anilist')`, a.mediaID(1))
	step("unlinked", "none dismissed", true)

	a.exec(`DELETE FROM metadata_dismissed WHERE media_id = ? AND provider = 'anilist'`, a.mediaID(1))
	step("automatic again", "none", true)
}
