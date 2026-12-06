package rest

import (
	"container/list"
	"sync"
	"time"
)

// segCache keeps recently fetched pages or video segments in memory, least recently used first out.
// Entries nobody has asked for in maxIdle are dropped too, so a cache that filled up during a reading
// or watching session gives its memory back afterwards instead of holding it until the server stops.
type segCache struct {
	mu      sync.Mutex
	max     int64
	maxIdle time.Duration
	size    int64
	ll      *list.List
	m       map[string]*list.Element
	now     func() time.Time
}

type segEntry struct {
	key  string
	data []byte
	ct   string
	used time.Time
}

func newSegCache(maxBytes int64, maxIdle time.Duration) *segCache {
	return &segCache{max: maxBytes, maxIdle: maxIdle, ll: list.New(), m: map[string]*list.Element{}, now: time.Now}
}

func (c *segCache) get(key string) (data []byte, ct string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.m[key]
	if !ok {
		return nil, "", false
	}
	c.ll.MoveToFront(el)
	e := el.Value.(*segEntry)
	e.used = c.now()
	return e.data, e.ct, true
}

func (c *segCache) put(key string, data []byte, ct string) {
	n := int64(len(data))
	c.mu.Lock()
	defer c.mu.Unlock()
	if n == 0 || n > c.max {
		return
	}
	now := c.now()
	if el, ok := c.m[key]; ok {
		e := el.Value.(*segEntry)
		c.size += n - int64(len(e.data))
		e.data, e.ct, e.used = data, ct, now
		c.ll.MoveToFront(el)
	} else {
		c.m[key] = c.ll.PushFront(&segEntry{key: key, data: data, ct: ct, used: now})
		c.size += n
	}
	c.evictLocked()
}

// sweep drops the entries nobody has asked for in maxIdle. They sit at the back of the list, so it
// stops at the first one still in use.
func (c *segCache) sweep() {
	c.mu.Lock()
	defer c.mu.Unlock()
	cutoff := c.now().Add(-c.maxIdle)
	for back := c.ll.Back(); back != nil; back = c.ll.Back() {
		e := back.Value.(*segEntry)
		if e.used.After(cutoff) {
			return
		}
		c.removeLocked(back)
	}
}

// setMax changes the cache's size, evicting the least recently used entries
// to fit. A size of 0 empties it and keeps it empty.
func (c *segCache) setMax(maxBytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.max = maxBytes
	c.evictLocked()
}

// clear drops every entry but keeps the size limit.
func (c *segCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	c.m = map[string]*list.Element{}
	c.size = 0
}

func (c *segCache) evictLocked() {
	for c.size > c.max {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.removeLocked(back)
	}
}

func (c *segCache) removeLocked(el *list.Element) {
	e := el.Value.(*segEntry)
	c.size -= int64(len(e.data))
	delete(c.m, e.key)
	c.ll.Remove(el)
}

// Default in-memory cache sizes for a desktop or standalone server.
const (
	DefaultMangaImageCacheBytes = 384 << 20
	DefaultStreamCacheBytes     = 256 << 20
)

// How long a cached page or video segment is kept once nobody asks for it: long enough to page back
// and forth or rewind, short enough that the memory comes back soon after the session ends.
const (
	mangaImageIdle    = 10 * time.Minute
	streamSegmentIdle = 5 * time.Minute
)

// SweepCaches drops cached pages and video segments nobody has asked for in a while. The server runs
// it every minute.
func SweepCaches() {
	mangaImages.sweep()
	streamSegments.sweep()
}

// SetCacheLimits sizes the in-memory caches of manga pages and video
// segments, in bytes. A value <= 0 leaves that cache as it is. Embedders on
// small devices set them low.
func SetCacheLimits(mangaImageBytes, streamBytes int64) {
	if mangaImageBytes > 0 {
		mangaImages.setMax(mangaImageBytes)
	}
	if streamBytes > 0 {
		streamSegments.setMax(streamBytes)
	}
}

// TrimCaches empties the in-memory caches, for when the system asks the app
// to give memory back.
func TrimCaches() {
	mangaImages.clear()
	streamSegments.clear()
}
