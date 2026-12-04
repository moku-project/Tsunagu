// Package embedded runs Tsunagu inside another app's process, using only gomobile-bindable types.
// The app provides the extension host: a loopback gRPC sandbox server checking the token passed to Start.
package embedded

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"tsunagu/backend/internal/download"
	"tsunagu/backend/internal/server"
)

var (
	mu          sync.Mutex
	running     *server.Server
	apiToken    string
	preferAPK   = true
	videoEngine VideoEngine
	discovery   SyncDiscovery
)

// SetPreferAPK sends APKs to hosts that load them natively (Android) and JARs otherwise; applies on the next Start.
func SetPreferAPK(v bool) {
	mu.Lock()
	defer mu.Unlock()
	preferAPK = v
}

// Version is set at build time with -ldflags.
var Version = "dev"

// Start runs the server on a random loopback port; with an empty sandboxAddr, attach the host later with AttachSandbox.
func Start(dataDir, sandboxAddr, sandboxToken string) error {
	mu.Lock()
	defer mu.Unlock()
	if running != nil {
		return errors.New("tsunagu is already running")
	}
	setupLog(dataDir)
	applyMemoryLimit()

	token, err := randomToken()
	if err != nil {
		return err
	}
	srv, err := server.Start(server.Options{
		DataDir:         dataDir,
		Version:         Version,
		HTTPAddr:        "127.0.0.1:0",
		APIToken:        token,
		ExternalSandbox: true,
		SandboxAddr:     sandboxAddr,
		SandboxToken:    sandboxToken,
		PreferAPK:       preferAPK,
		VideoEngine:     engineOption(),
		SyncDiscovery:   discoveryOption(),

		MangaImageCacheBytes: int64(mangaCacheMB) << 20,
		StreamCacheBytes:     int64(streamCacheMB) << 20,
	})
	if err != nil {
		return err
	}
	running, apiToken = srv, token
	return nil
}

// AttachSandbox connects the server to the app's extension host and waits up to 10 seconds for it to answer.
func AttachSandbox(sandboxAddr, sandboxToken string) error {
	mu.Lock()
	defer mu.Unlock()
	if running == nil {
		return errors.New("tsunagu is not running")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return running.AttachSandbox(ctx, sandboxAddr, sandboxToken)
}

// LocalSourceDir is the local-media folder (<kind>/<series>/<chapter>/...), scanned by rescanLocalMedia; empty when stopped.
func LocalSourceDir() string {
	mu.Lock()
	defer mu.Unlock()
	if running == nil {
		return ""
	}
	return running.LocalSourceDir()
}

// Stop shuts the server down; Start may be called again afterwards.
func Stop() error {
	mu.Lock()
	defer mu.Unlock()
	if running == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := running.Shutdown(ctx)
	running, apiToken = nil, ""
	log.SetOutput(os.Stderr)
	closeLog()
	return err
}

// BaseURL is where the API listens, or "" when stopped.
func BaseURL() string {
	mu.Lock()
	defer mu.Unlock()
	if running == nil {
		return ""
	}
	return running.URL
}

// APIToken must be sent as a bearer token on every request. Other apps on the
// device can reach loopback ports too, so the API is never left open.
func APIToken() string {
	mu.Lock()
	defer mu.Unlock()
	return apiToken
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func setupLog(dataDir string) {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return
	}
	path := filepath.Join(dataDir, "tsunagu.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 4<<20 {
		_ = os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	// Each Start used to open the log again without closing the last one, so
	// an app restarting the server in-process leaked a file per restart.
	closeLog()
	logFile = f
}

// logFile is the open log, closed on Stop or the next Start. Called with mu held.
var logFile io.Closer

func closeLog() {
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
}

// engineOption returns a nil interface when unset, since a wrapped nil engine would disable ffmpeg.
func engineOption() download.VideoDownloadEngine {
	if videoEngine == nil {
		return nil
	}
	return videoAdapter{videoEngine}
}
