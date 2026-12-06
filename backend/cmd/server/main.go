package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"tsunagu/backend/internal/config"
	"tsunagu/backend/internal/logfile"
	"tsunagu/backend/internal/server"
)

// softMemoryLimit is the in-memory page and video caches at their default caps plus room for the rest.
const softMemoryLimit = 1152 << 20

var (
	serverVersion   = "dev"
	serverBuildTime = "unknown"
)

func setupFileLog(dataDir string) {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	dir := dataDir
	if dir == "" {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	// Rotates itself at 10 MB, keeping one older file as tsunagu.log.old.
	f, err := logfile.Open(filepath.Join(dir, "tsunagu.log"), logfile.DefaultMaxBytes, 0o644)
	if err != nil {
		return
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	log.Printf("=== %s %s (%s) starting, pid %d ===", server.Name, serverVersion, serverBuildTime, os.Getpid())
}

func main() {
	dataDir := flag.String("data-dir", "", "root directory for the DB, caches, extensions and downloads")
	configPath := flag.String("config", "", "path to tsunagu.toml (defaults to <data-dir>/tsunagu.toml)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Printf("%s %s (%s)\n", server.Name, serverVersion, serverBuildTime)
		return
	}
	if flag.NArg() > 0 && flag.Arg(0) == "config" {
		runConfigCLI(flag.Args()[1:], config.Options{ConfigPath: *configPath, DataDir: *dataDir})
		return
	}

	setupFileLog(*dataDir)
	// Without a limit the Go heap may grow to twice what is live before collecting, which on top of the
	// page and video caches is more than a small NAS wants to give. A soft limit makes the collector work
	// harder near it instead; GOMEMLIMIT still overrides it.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(softMemoryLimit)
	}

	srv, err := server.Start(server.Options{
		DataDir:    *dataDir,
		ConfigPath: *configPath,
		Version:    serverVersion,
		BuildTime:  serverBuildTime,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("TSUNAGU_READY url=%s version=%s\n", srv.URL, serverVersion)
	_ = os.Stdout.Sync()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	// Opt-in only: under systemd or Docker stdin is often closed or /dev/null
	// from the start, and a standalone server must not exit there.
	var stdinClosed <-chan struct{}
	if os.Getenv("TSUNAGU_EXIT_WITH_STDIN") == "1" {
		stdinClosed = watchStdin(os.Stdin)
	}
	select {
	case <-stop:
		log.Print("shutting down")
	case <-stdinClosed:
		log.Print("stdin closed; shutting down")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
}

// watchStdin returns a channel closed once r reaches EOF or fails to read.
// An app that runs the server as a child process keeps a pipe to its stdin
// open and sets TSUNAGU_EXIT_WITH_STDIN=1; the pipe closes when the app
// exits, even if it crashed, so the server shuts down instead of being left
// orphaned (Windows and macOS have no parent-death signal).
func watchStdin(r io.Reader) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, r)
		close(done)
	}()
	return done
}
