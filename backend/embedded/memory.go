package embedded

import (
	"math"
	"os"
	"runtime/debug"
)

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

func SetCacheSizesMB(mangaPages, videoSegments int) {
	mu.Lock()
	defer mu.Unlock()
	mangaCacheMB, streamCacheMB = orDefault(mangaPages, defaultMangaCacheMB), orDefault(videoSegments, defaultStreamCacheMB)
}

// SetMemoryLimitMB sets the Go heap soft limit in MiB; 0 is the default, -1 disables it.
func SetMemoryLimitMB(limit int) {
	mu.Lock()
	defer mu.Unlock()
	memoryLimitMB = orDefault(limit, defaultMemoryLimitMB)
}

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
