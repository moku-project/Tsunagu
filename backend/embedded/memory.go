package embedded

import (
	"math"
	"os"
	"runtime/debug"
)

// Phones have little memory to spare, and Android kills a backgrounded app
// that holds on to a lot, so the embedded server starts with small caches
// and a soft heap limit.
const (
	defaultMangaCacheMB  = 48
	defaultStreamCacheMB = 32
	defaultMemoryLimitMB = 384
)

var (
	mangaCacheMB  = defaultMangaCacheMB
	streamCacheMB = defaultStreamCacheMB
	memoryLimitMB = defaultMemoryLimitMB
)

// SetCacheSizesMB sizes the in-memory caches of manga pages and video
// segments, in MiB; 0 keeps the embedded default. Applies on the next Start.
func SetCacheSizesMB(mangaPages, videoSegments int) {
	mu.Lock()
	defer mu.Unlock()
	mangaCacheMB, streamCacheMB = orDefault(mangaPages, defaultMangaCacheMB), orDefault(videoSegments, defaultStreamCacheMB)
}

// SetMemoryLimitMB sets the Go heap's soft limit in MiB, past which the
// collector works harder to stay under it; 0 keeps the embedded default and
// -1 turns the limit off. A GOMEMLIMIT environment variable wins. Applies on
// the next Start.
func SetMemoryLimitMB(limit int) {
	mu.Lock()
	defer mu.Unlock()
	memoryLimitMB = orDefault(limit, defaultMemoryLimitMB)
}

// TrimMemory empties the server's in-memory caches and hands freed memory
// back to the system. Call it from Android's onTrimMemory (or iOS's memory
// warning); it is safe whether or not the server is running.
func TrimMemory() {
	mu.Lock()
	srv := running
	mu.Unlock()
	if srv != nil {
		srv.TrimMemory()
	} else {
		debug.FreeOSMemory()
	}
}

func orDefault(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// applyMemoryLimit is called with mu held.
func applyMemoryLimit() {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	if memoryLimitMB < 0 {
		debug.SetMemoryLimit(math.MaxInt64) // no limit
		return
	}
	debug.SetMemoryLimit(int64(memoryLimitMB) << 20)
}
