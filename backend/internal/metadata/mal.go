package metadata

import (
	"context"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"tsunagu/backend/internal/tracker"
)

// malCache expires so a relinked tracker or metadata match is picked up.
var malCache sync.Map // media id -> malEntry

type malEntry struct {
	id int
	at time.Time
}

const malCacheTTL = time.Hour

func rememberMal(mediaID int64, id int) {
	malCache.Store(mediaID, malEntry{id, time.Now()})
}

var malGroup singleflight.Group

// malWait caps how long a caller waits for a (possibly live, rate-limited) MAL lookup.
const malWait = 400 * time.Millisecond

func (m *Manager) MalID(ctx context.Context, mediaID int64) (int, error) {
	if v, ok := malCache.Load(mediaID); ok && time.Since(v.(malEntry).at) < malCacheTTL {
		return v.(malEntry).id, nil
	}

	key := strconv.FormatInt(mediaID, 10)
	done := make(chan struct{})
	var result int
	var resultErr error
	go func() {
		v, err, _ := malGroup.Do(key, func() (any, error) {
			return m.fetchMalID(context.Background(), mediaID)
		})
		if err == nil {
			result = v.(int)
		} else {
			resultErr = err
		}
		close(done)
	}()

	select {
	case <-done:
		return result, resultErr
	case <-time.After(malWait):
		return 0, nil
	}
}

// malFinder is a lookup that knows an entry's MyAnimeList id.
type malFinder interface {
	MalID(ctx context.Context, providerID string) (int, error)
}

func (m *Manager) fetchMalID(ctx context.Context, mediaID int64) (int, error) {
	var anilistID string
	if links, err := m.q.ListTrackerLinksByMedia(ctx, mediaID); err == nil {
		accts, _ := m.q.ListTrackerAccounts(ctx)
		typeByAcct := map[int64]string{}
		for _, a := range accts {
			typeByAcct[a.ID] = a.TrackerType
		}
		for _, l := range links {
			switch typeByAcct[l.TrackerAccountID] {
			case tracker.MALKey:
				if n, ok := tracker.MALID(l.ExternalTrackerID); ok {
					rememberMal(mediaID, n)
					return n, nil
				}
			case tracker.AniListKey:
				anilistID = l.ExternalTrackerID
			}
		}
	}

	if link, err := m.Link(ctx, mediaID); err == nil && link != nil {
		anilistID = link.ProviderID
	} else if err != nil {
		return 0, err
	}
	src, err := m.lookup(ctx, AniList)
	if err != nil || anilistID == "" {
		return 0, nil
	}
	finder, ok := src.Lookup.(malFinder)
	if !ok {
		return 0, nil
	}
	mal, err := finder.MalID(ctx, anilistID)
	if err != nil {
		return 0, err
	}
	rememberMal(mediaID, mal)
	return mal, nil
}
