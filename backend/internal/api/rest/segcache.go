package rest

import (
	"container/list"
	"sync"
	"time"
)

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

func (c *segCache) setMax(maxBytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.max = maxBytes
	c.evictLocked()
}

// drop removes one entry.
func (c *segCache) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.m[key]; ok {
		c.removeLocked(el)
	}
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
	DefaultMangaImageCacheBytes = 128 << 20
	DefaultStreamCacheBytes     = 96 << 20
)

const (
	mangaImageIdle    = 10 * time.Minute
	streamSegmentIdle = 5 * time.Minute
)

func SweepCaches() {
	mangaImages.sweep()
	streamSegments.sweep()
	sweepWarmed()
}

func SetCacheLimits(mangaImageBytes, streamBytes int64) {
	if mangaImageBytes > 0 {
		mangaImages.setMax(mangaImageBytes)
	}
	if streamBytes > 0 {
		streamSegments.setMax(streamBytes)
	}
}

func TrimCaches() {
	mangaImages.clear()
	streamSegments.clear()
}
