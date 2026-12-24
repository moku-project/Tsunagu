package tracker

import (
	"sync"
	"time"
)

// How long a library list answers binds, so an import doesn't fetch each title again.
const libraryListTTL = 15 * time.Minute

type cachedLibraryEntry struct {
	entry LibraryEntry
	at    time.Time
}

type libraryCache struct {
	mu   sync.Mutex
	byID map[string]cachedLibraryEntry
}

func (c *libraryCache) remember(entries []LibraryEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = make(map[string]cachedLibraryEntry, len(entries))
	}
	now := time.Now()
	for _, e := range entries {
		if e.RemoteID == "" {
			continue
		}
		c.byID[e.RemoteID] = cachedLibraryEntry{entry: e, at: now}
	}
}

func (c *libraryCache) track(remoteID string) (Track, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byID[remoteID]
	if !ok || time.Since(e.at) > libraryListTTL {
		return Track{}, false
	}
	return trackFromLibrary(e.entry), true
}

func trackFromLibrary(e LibraryEntry) Track {
	return Track{
		RemoteID:        e.RemoteID,
		Title:           e.Title,
		URL:             e.URL,
		TotalChapters:   e.TotalChapters,
		Status:          e.Status,
		Score:           e.Score,
		LastChapterRead: e.Progress,
	}
}
