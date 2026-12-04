package rest

import (
	"bytes"
	"testing"
)

func TestSegCacheLRUEviction(t *testing.T) {
	c := newSegCache(100)
	c.put("a", bytes.Repeat([]byte{1}, 40), "video/mp4")
	c.put("b", bytes.Repeat([]byte{2}, 40), "video/mp4")
	if _, _, ok := c.get("a"); !ok {
		t.Fatal("a should still be cached")
	}

	c.put("c", bytes.Repeat([]byte{3}, 40), "video/mp4")
	if _, _, ok := c.get("b"); ok {
		t.Error("b should have been evicted")
	}
	if _, _, ok := c.get("a"); !ok {
		t.Error("a should survive (was touched)")
	}
	if _, ct, ok := c.get("c"); !ok || ct != "video/mp4" {
		t.Error("c missing or wrong content-type")
	}
}

func TestSegCacheRejectsOversized(t *testing.T) {
	c := newSegCache(50)
	c.put("big", bytes.Repeat([]byte{0}, 100), "x")
	if _, _, ok := c.get("big"); ok {
		t.Error("object larger than cache must not be stored")
	}
}

// The caches never shrank; Android needs to give memory back when asked.
func TestSegCacheShrinkAndClear(t *testing.T) {
	c := newSegCache(100)
	c.put("a", bytes.Repeat([]byte{1}, 40), "x")
	c.put("b", bytes.Repeat([]byte{2}, 40), "x")
	c.setMax(50)
	if _, _, ok := c.get("a"); ok {
		t.Error("shrinking should evict the least recently used entry")
	}
	if _, _, ok := c.get("b"); !ok {
		t.Error("b should fit the smaller cache")
	}
	c.clear()
	if _, _, ok := c.get("b"); ok || c.size != 0 {
		t.Error("clear left entries behind")
	}
	c.put("c", bytes.Repeat([]byte{3}, 40), "x")
	if _, _, ok := c.get("c"); !ok {
		t.Error("the cache should keep working after clear")
	}
}
