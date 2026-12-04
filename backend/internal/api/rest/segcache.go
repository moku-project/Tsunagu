package rest

import (
	"container/list"
	"sync"
)

type segCache struct {
	mu   sync.Mutex
	max  int64
	size int64
	ll   *list.List
	m    map[string]*list.Element
}

type segEntry struct {
	key  string
	data []byte
	ct   string
}

func newSegCache(maxBytes int64) *segCache {
	return &segCache{max: maxBytes, ll: list.New(), m: map[string]*list.Element{}}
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
	return e.data, e.ct, true
}

func (c *segCache) put(key string, data []byte, ct string) {
	n := int64(len(data))
	c.mu.Lock()
	defer c.mu.Unlock()
	if n == 0 || n > c.max {
		return
	}
	if el, ok := c.m[key]; ok {
		e := el.Value.(*segEntry)
		c.size += n - int64(len(e.data))
		e.data, e.ct = data, ct
		c.ll.MoveToFront(el)
	} else {
		c.m[key] = c.ll.PushFront(&segEntry{key: key, data: data, ct: ct})
		c.size += n
	}
	c.evictLocked()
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
		e := back.Value.(*segEntry)
		c.size -= int64(len(e.data))
		delete(c.m, e.key)
		c.ll.Remove(back)
	}
}

// Default in-memory cache sizes for a desktop or standalone server.
const (
	DefaultMangaImageCacheBytes = 384 << 20
	DefaultStreamCacheBytes     = 256 << 20
)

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
