package server

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	gosync "sync"
	"time"

	"tsunagu/backend/internal/api/graph"
	"tsunagu/backend/internal/api/rest"
	"tsunagu/backend/internal/auth"
	"tsunagu/backend/internal/automation"
	"tsunagu/backend/internal/backup"
	"tsunagu/backend/internal/config"
	"tsunagu/backend/internal/contentfilter"
	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/download"
	"tsunagu/backend/internal/flaresolverr"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/metadata"
	"tsunagu/backend/internal/metadata/anilist"
	"tsunagu/backend/internal/metadata/animedb"
	"tsunagu/backend/internal/metadata/dataset"
	"tsunagu/backend/internal/metadata/mangabaka"
	"tsunagu/backend/internal/mokusync"
	"tsunagu/backend/internal/sandbox"
	"tsunagu/backend/internal/sleep"
	"tsunagu/backend/internal/streamresolve"
	"tsunagu/backend/internal/sync"
	"tsunagu/backend/internal/titles"
	"tsunagu/backend/internal/tracker"
)

const Name = "Tsunagu"

type Options struct {
	DataDir    string
	ConfigPath string
	Version    string
	BuildTime  string

	// Set by embedders; each overrides its config value without persisting it.
	HTTPAddr string
	APIToken string

	// ExternalSandbox: the embedder runs the host at SandboxAddr (empty until AttachSandbox); never spawn one.
	ExternalSandbox bool
	SandboxAddr     string
	SandboxToken    string

	// For hosts that load extension APKs natively.
	PreferAPK bool

	// VideoEngine downloads episodes in-process instead of running ffmpeg.
	VideoEngine download.VideoDownloadEngine

	// NoSyncListener: this instance only dials out to paired devices and never listens on the LAN.
	NoSyncListener bool

	SyncDiscovery func(ctx context.Context, self string) ([]mokusync.Nearby, error)

	// Cache sizes in bytes; 0 keeps the defaults.
	MangaImageCacheBytes int64
	StreamCacheBytes     int64
}

type Server struct {
	// URL is the loopback base URL clients on this machine should use.
	URL string

	http     *http.Server
	sandbox  *sandbox.SupervisedClient
	q        *sqlcgen.Queries
	local    *localsource.Scanner
	cleanups []func()

	// Background tasks run on life so an in-process restart (Android) stops them.
	life     context.Context
	stopLife context.CancelFunc
	bg       gosync.WaitGroup

	Sync *mokusync.Engine
}

// LocalSourceDir is the local-media folder that rescanLocalMedia scans.
func (s *Server) LocalSourceDir() string { return s.local.LocalDir() }

// AttachSandbox attaches the embedder's host and waits for it, so a dead host fails here, not on first use.
func (s *Server) AttachSandbox(ctx context.Context, addr, token string) error {
	if err := s.sandbox.Attach(addr, token); err != nil {
		return err
	}
	_, err := s.sandbox.Ensure(ctx)
	return err
}

func Start(opts Options) (*Server, error) {
	s := &Server{}
	s.life, s.stopLife = context.WithCancel(context.Background())
	life := s.life
	ok := false
	defer func() {
		if !ok {
			s.runCleanups()
		}
	}()

	mangaCache, streamCache := opts.MangaImageCacheBytes, opts.StreamCacheBytes
	if mangaCache <= 0 {
		mangaCache = rest.DefaultMangaImageCacheBytes
	}
	if streamCache <= 0 {
		streamCache = rest.DefaultStreamCacheBytes
	}
	rest.SetCacheLimits(mangaCache, streamCache)

	bootCfg, tomlPath, activeKeys, err := config.Load(config.Options{ConfigPath: opts.ConfigPath, DataDir: opts.DataDir})
	if err != nil {
		return nil, fmt.Errorf("loading config: %w", err)
	}
	if opts.HTTPAddr != "" {
		bootCfg.HTTPAddr = opts.HTTPAddr
	}
	if wd, wdErr := os.Getwd(); wdErr == nil {
		log.Printf("working directory: %s", wd)
	}
	if absData, absErr := filepath.Abs(bootCfg.DataDir); absErr == nil {
		log.Printf("data directory: %s", absData)
	} else {
		log.Printf("data directory: %s (unresolved: %v)", bootCfg.DataDir, absErr)
	}
	log.Printf("config file: %s", tomlPath)

	wantAddr := bootCfg.HTTPAddr
	if !strings.Contains(wantAddr, ":") {
		wantAddr = ":" + wantAddr
	}
	ln, err := net.Listen("tcp", wantAddr)
	if err != nil {
		host, _, _ := net.SplitHostPort(wantAddr)
		ln, err = net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			return nil, fmt.Errorf("listen: %w", err)
		}
		log.Printf("address %s unavailable, bound %s instead", wantAddr, ln.Addr())
	}
	s.cleanups = append(s.cleanups, func() { _ = ln.Close() })
	boundAddr := ln.Addr().String()

	// SQLite reads this once, before its first open; Android has no /tmp, and elsewhere /tmp may be RAM.
	if os.Getenv("SQLITE_TMPDIR") == "" {
		_ = os.Setenv("SQLITE_TMPDIR", filepath.Dir(bootCfg.DBPath))
	}
	// A restore staged through the API replaces the database before anything opens it.
	if restored, err := backup.ApplyPending(context.Background(), bootCfg.DBPath, filepath.Join(bootCfg.DataDir, "backups")); err != nil {
		log.Printf("%v; starting on the existing database", err)
	} else if restored {
		log.Print("restored the database from a snapshot; the one it replaced is in backups/ as pre-restore-*.db")
	}
	conn, err := db.Open(bootCfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("opening db: %w", err)
	}
	s.cleanups = append(s.cleanups, func() { _ = conn.Close() })
	if err := db.CompactIfDue(conn); err != nil {
		log.Printf("%v; carrying on uncompacted", err)
	}
	q := sqlcgen.New(conn)
	s.q = q

	fsDir, _ := filepath.Abs(filepath.Join(filepath.Dir(bootCfg.DBPath), "flaresolverr"))
	fsMgr := flaresolverr.NewManager(fsDir)
	s.cleanups = append(s.cleanups, fsMgr.Shutdown)

	store := config.NewStore(bootCfg, q, tomlPath, activeKeys)

	cfMgr, err := contentfilter.New(life, q)
	if err != nil {
		return nil, fmt.Errorf("content filter: %w", err)
	}
	store.OnChange("content_filter_level", func(context.Context) {
		cfMgr.SetLevel(contentfilter.ParseLevel(store.Config().ContentFilterLevel))
	})

	if err := store.Sync(context.Background()); err != nil {
		return nil, fmt.Errorf("syncing config: %w", err)
	}
	fsMgr.ApplyConfig(store.Config().CloudflareSolverMode, store.Config().CloudflareSolverURL)
	cfMgr.SetLevel(contentfilter.ParseLevel(store.Config().ContentFilterLevel))

	cfg := store.Config()
	if opts.APIToken != "" {
		cfg.APIToken = opts.APIToken
	}
	if opts.SandboxAddr != "" {
		cfg.SandboxAddr = opts.SandboxAddr
	}
	if cfg.PublicURL == "" || strings.HasPrefix(cfg.PublicURL, "http://localhost:6007") {
		host, port, _ := net.SplitHostPort(boundAddr)
		if host == "" || host == "::" || host == "0.0.0.0" {
			host = "127.0.0.1"
		}
		cfg.PublicURL = "http://" + net.JoinHostPort(host, port)
	}
	if absCacheDir, err := filepath.Abs(cfg.JarCacheDir); err == nil {
		cfg.JarCacheDir = absCacheDir
	}

	absMediaDir, err := filepath.Abs(cfg.MediaDir)
	if err != nil {
		return nil, fmt.Errorf("resolving media dir: %w", err)
	}
	if err := os.MkdirAll(absMediaDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating media dir: %w", err)
	}

	syncer := sync.New(conn, q, cfg.JarCacheDir, absMediaDir)
	syncer.SetPreferAPK(opts.PreferAPK)
	if n, err := syncer.BackfillChapterNumbers(context.Background()); err != nil {
		log.Printf("chapter-number backfill: %v", err)
	} else if n > 0 {
		log.Printf("chapter-number backfill: recovered %d chapter numbers from titles", n)
	}
	if n, err := titles.BackfillNames(context.Background(), conn); err != nil {
		log.Printf("title-name backfill: %v", err)
	} else if n > 0 {
		log.Printf("title-name backfill: recorded the names of %d sources", n)
	}
	// Retiring a tracker is deleting its file and its line here.
	trackerMgr := tracker.NewManager(q, []tracker.Service{
		tracker.NewAniList(cfg.AniListClientID),
		tracker.NewMAL(tracker.MALConfig{ClientID: cfg.MALClientID, ClientSecret: cfg.MALClientSecret, PublicURL: cfg.PublicURL}),
	})
	// The metadata sources, in the order their details win. Removing one here drops what it stored on the next start.
	metadataMgr := metadata.NewManager(conn, q, []metadata.Source{anilist.Source(), mangabaka.Source(), animedb.Source()}, cfMgr)
	if err := metadataMgr.RecordOrder(context.Background()); err != nil {
		return nil, fmt.Errorf("record the metadata sources: %w", err)
	}
	// Unpacked beside the database, so the free-space check looks at the disk it lands on and leftovers are found again.
	datasetDir, err := filepath.Abs(filepath.Dir(cfg.DBPath))
	if err != nil {
		return nil, fmt.Errorf("resolve the database folder: %w", err)
	}
	imports := map[string]*dataset.Importer{}
	for _, src := range metadataMgr.Sources() {
		if src.Download == nil {
			continue
		}
		im := dataset.New(conn, datasetDir, src, dataset.Settings{
			Enabled:      func() (bool, error) { return metadataMgr.Switch(life, src, "enabled") },
			AllowMetered: func() bool { return store.Config().MetadataImportMetered },
			Keep:         func() (bool, error) { return metadataMgr.Switch(life, src, "keep") },
		}, cfMgr)
		imports[src.Key] = im
		metadataMgr.UseLocal(src.Key, im)
	}
	dataset.RemoveRetired(datasetDir, imports)
	store.OnChange("metadata_import_metered", func(ctx context.Context) {
		for _, im := range imports {
			im.Wake(ctx)
		}
	})
	syncer.SetEnricher(metadataMgr)
	syncer.SetRecomputer(cfMgr)
	syncer.SetBrowseFilter(cfMgr.BrowseAllowed)
	syncer.Titles().OnStored(metadataMgr.Stored)
	s.goBG(func() { metadataMgr.RunLocalMatching(life) })
	s.goBG(func() { metadataMgr.RunLookups(life) })

	sandboxAddr := cfg.SandboxAddr
	if opts.ExternalSandbox {
		// No fallback to the configured port: it could dial an unrelated listener.
		sandboxAddr = opts.SandboxAddr
	}
	supervised := sandbox.NewSupervised(sandbox.SupervisedConfig{
		JarPath:       cfg.SandboxJarPath,
		Port:          cfg.SandboxPort,
		ExtensionsDir: cfg.SandboxExtDir,
		StorageDir:    cfg.SandboxStorageDir,
		NovelEnabled:  cfg.NovelEnabled,
		Addr:          sandboxAddr,
		Token:         opts.SandboxToken,
		External:      opts.ExternalSandbox,
		IdleTimeout:   cfg.IdleTimeout(),
		HeapMB:        cfg.SandboxHeapMB,
		FlareSolverrURLFunc: func() string {
			if store.Config().CloudflareSolverMode == flaresolverr.ModeDisabled {
				return ""
			}
			return strings.TrimRight(cfg.PublicURL, "/") + "/internal/flaresolverr"
		},
	})
	s.sandbox = supervised
	s.cleanups = append(s.cleanups, supervised.Shutdown)

	applyCloudflare := func(ctx context.Context) {
		c := store.Config()
		fsMgr.ApplyConfig(c.CloudflareSolverMode, c.CloudflareSolverURL)
		// sandbox only reads SANDBOX_FLARESOLVERR_URL at spawn, so kick it
		supervised.Restart()
	}
	store.OnChange("cloudflare_solver_mode", applyCloudflare)
	store.OnChange("cloudflare_solver_url", applyCloudflare)
	applySpawnOptions := func(context.Context) {
		c := store.Config()
		supervised.SetSpawnOptions(c.NovelEnabled, c.SandboxHeapMB)
		supervised.Restart()
	}
	store.OnChange("novel_enabled", applySpawnOptions)
	store.OnChange("sandbox_heap_mb", applySpawnOptions)

	s.goBG(func() {
		ctx, cancel := context.WithTimeout(life, 3*time.Minute)
		defer cancel()
		start := time.Now()
		if err := reloadInstalledExtensions(ctx, syncer, supervised); err != nil {
			log.Printf("warning: could not reload installed extensions on startup: %v (after %s)", err, time.Since(start).Round(time.Second))
		} else {
			log.Printf("reloaded installed extensions in %s", time.Since(start).Round(time.Second))
		}
	})

	resolveDownloadsDir := func() string {
		d := strings.TrimSpace(store.Config().DownloadsDir)
		if d == "" {
			return absMediaDir
		}
		if abs, err := filepath.Abs(d); err == nil {
			return abs
		}
		return d
	}
	// One record of which source serves each chapter, shared by reading, the API and downloads.
	serving := titles.NewServing(q)
	downloadMgr := download.New(q, supervised, absMediaDir, resolveDownloadsDir(), store.Config().MangaDownloadFormat)
	downloadMgr.SetServing(serving)
	downloadMgr.SetDB(conn)
	if opts.VideoEngine != nil {
		downloadMgr.SetVideoEngine(opts.VideoEngine)
	}
	downloadMgr.Start()
	s.cleanups = append(s.cleanups, downloadMgr.Shutdown)
	store.OnChange("downloads_dir", func(context.Context) {
		downloadMgr.SetDownloadsDir(resolveDownloadsDir())
	})
	store.OnChange("manga_download_format", func(context.Context) {
		downloadMgr.SetImageFormat(store.Config().MangaDownloadFormat)
	})

	automationMgr := automation.New(q, downloadMgr, syncer)
	s.goBG(func() { automationMgr.Run(life) })
	s.goBG(func() { syncer.RunLibraryUpdates(life, supervised) })
	s.goBG(func() { syncer.RunPrefetch(life, supervised) })

	resolveLocalSourceDir := func() string {
		d := strings.TrimSpace(store.Config().LocalSourceDir)
		if d == "" {
			return ""
		}
		if abs, err := filepath.Abs(d); err == nil {
			return abs
		}
		return d
	}
	localScanner := localsource.New(q, absMediaDir)
	localScanner.SetDB(conn)
	s.local = localScanner
	localScanner.SetEnricher(metadataMgr)
	localScanner.SetLocalDir(resolveLocalSourceDir())
	store.OnChange("local_source_dir", func(context.Context) {
		localScanner.SetLocalDir(resolveLocalSourceDir())
	})

	streamResolver := streamresolve.New(supervised)

	if cfg.MetadataBackfill {
		s.goBG(func() { metadataMgr.Backfill(life) })
	}
	s.goBG(func() {
		pruned, err := metadataMgr.Prune(life)
		if err != nil {
			log.Printf("metadata: %v", err)
		}
		// Ranks read genres, so they wait for titles resolved under a new vocabulary or set of sources.
		resolved, err := syncer.Titles().ResolveAll(life)
		if err != nil {
			log.Printf("resolve titles: %v", err)
		}
		if resolved || pruned {
			_ = cfMgr.RecomputeAll(life)
			return
		}
		cfMgr.RecomputeIfStale(life)
	})
	s.goBG(func() { pruneBrowsedDaily(life, syncer, func() bool { return store.Config().PruneBrowsed }) })
	s.goBG(func() {
		syncer.RunDetailsFetch(life, supervised, func() bool { return store.Config().SourceDetailsFetch })
	})
	store.OnChange("source_details_fetch", func(context.Context) { syncer.WakeDetailsFetch() })
	for _, im := range imports {
		s.goBG(func() { im.Run(life) })
	}
	s.goBG(func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-t.C:
				rest.SweepCaches()
			}
		}
	})

	if h := cfg.TrackerPollHours; h > 0 {
		s.goBG(func() { trackerMgr.RunPolls(life, time.Duration(h)*time.Hour) })
	}

	if h := cfg.BackupIntervalHours; h > 0 {
		s.goBG(func() {
			backup.RunScheduled(life, conn, filepath.Join(cfg.DataDir, "backups"),
				time.Duration(h)*time.Hour, time.Hour, cfg.BackupRetentionCount)
		})
	}

	mux := http.NewServeMux()

	mux.Handle("/content/", &rest.ContentHandler{Q: q, Sc: supervised, Sr: streamResolver, Serving: serving})
	mux.Handle("/proxy/cover/", &rest.CoverProxyHandler{Q: q, CoverCacheDir: filepath.Join(absMediaDir, "covers"), Sc: supervised})
	remoteImg := &rest.RemoteCoverProxyHandler{CoverCacheDir: filepath.Join(absMediaDir, "covers", "remote")}
	mux.Handle("/proxy/cover/remote/", remoteImg)
	mux.Handle("/proxy/img/", remoteImg)
	mux.Handle("/proxy/icon/", &rest.IconProxyHandler{Q: q, IconCacheDir: filepath.Join(absMediaDir, "icons")})
	mux.Handle("/internal/flaresolverr/", fsMgr.SolveHandler("/internal/flaresolverr"))
	mux.Handle("/api/backups/import-file", &rest.BackupImportHandler{Q: q, DB: conn, Cfg: store, Rerank: func() { s.goBG(func() { _ = cfMgr.RecomputeAll(life) }) }})
	mux.Handle("/api/backups/restore-file", &rest.DatabaseRestoreHandler{Cfg: store})
	mux.Handle("/api/extensions/install-file", &rest.ExtensionUploadHandler{Sy: syncer, Sc: supervised})
	mux.HandleFunc(tracker.CallbackPattern, trackerMgr.ServeCallback)
	authMgr := auth.New(q)
	syncEngine, err := mokusync.Open(context.Background(), conn)
	if err != nil {
		return nil, fmt.Errorf("opening moku-sync: %w", err)
	}
	mux.Handle("/api/sync/v1/", &mokusync.Handler{E: syncEngine})
	syncEngine.SetResolver(syncResolver{sy: syncer, sc: supervised})
	syncEngine.SetRecomputer(cfMgr)
	syncEngine.SetMatcher(metadataMgr)
	syncCtx, stopSync := context.WithCancel(life)
	s.cleanups = append(s.cleanups, stopSync)
	s.Sync = syncEngine
	syncEngine.SetDiscovery(mokusync.BrowseLAN)
	if opts.SyncDiscovery != nil {
		syncEngine.SetDiscovery(opts.SyncDiscovery)
	}
	if !opts.NoSyncListener && cfg.SyncAddr != "" {
		if err := s.listenForPeers(syncCtx, syncEngine, cfg.SyncAddr, opts.SyncDiscovery == nil); err != nil {
			log.Printf("moku-sync: other devices can't reach this one: %v", err)
		}
	}
	s.goBG(func() { syncEngine.Run(syncCtx, nil, 2*time.Second, time.Minute) })
	registerRoutes(mux, authMgr)
	webUI := newWebUI(store, opts.Version)
	webCtx, stopWebUI := context.WithCancel(life)
	s.cleanups = append(s.cleanups, stopWebUI)
	s.goBG(func() { webUI.Run(webCtx) })
	mux.Handle("/", webUI)
	registerGraphQL(mux, &graph.Resolver{
		Sy: syncer, Sc: supervised, Dm: downloadMgr, Au: automationMgr, Ls: localScanner, Tk: trackerMgr,
		Md: metadataMgr, Sr: streamResolver, Q: q, DB: conn, Fs: fsMgr, Cfg: store, Cf: cfMgr, Am: authMgr, Ms: syncEngine, Wu: webUI, Imports: imports, Sv: serving,
		MediaDir: absMediaDir, Name: Name, Version: opts.Version, BuildTime: opts.BuildTime,
	})

	s.http = &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: hostGuard(cfg.APIToken, cfg.PublicURL, cfg.AllowedOrigins, authMgr,
			corsMiddleware(cfg.AllowedOrigins, authMiddleware(cfg.APIToken, authMgr, logRequests(mux)))),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	if cfg.APIToken != "" {
		log.Print("API token required (Authorization: Bearer … or ?token=…)")
	} else if ip := net.ParseIP(readyHostOf(boundAddr)); (ip == nil || !ip.IsLoopback()) && !authMgr.PasswordSet(context.Background()) {
		log.Printf("WARNING: listening on %s with no password or API token; anyone on the network can use this server", boundAddr)
	}

	if cfg.PprofAddr != "" {
		pprofSrv := &http.Server{Addr: cfg.PprofAddr, ReadHeaderTimeout: 10 * time.Second}
		s.cleanups = append(s.cleanups, func() { _ = pprofSrv.Close() })
		go func() {
			log.Printf("pprof on %s", cfg.PprofAddr)
			_ = pprofSrv.ListenAndServe()
		}()
	}

	readyHost, readyPort, _ := net.SplitHostPort(boundAddr)
	if readyHost == "" || readyHost == "::" || readyHost == "0.0.0.0" {
		readyHost = "127.0.0.1"
	}
	s.URL = "http://" + net.JoinHostPort(readyHost, readyPort)

	go func() {
		log.Printf("tsunagu %s listening on %s", opts.Version, boundAddr)
		if err := s.http.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("server error: %v", err)
		}
	}()

	ok = true
	return s, nil
}

func (s *Server) BrowserCookies(ctx context.Context, extensionID, url, stateJSON string, apply bool) (string, error) {
	if _, err := s.q.GetExtensionByPackageName(ctx, extensionID); err != nil {
		return "", fmt.Errorf("unknown source %q", extensionID)
	}
	client, err := s.sandbox.Ensure(ctx)
	if err != nil {
		return "", err
	}
	return client.BrowserCookies(ctx, url, stateJSON, apply)
}

func (s *Server) TrimMemory() {
	rest.TrimCaches()
	debug.FreeOSMemory()
}

// shutdownGrace caps Shutdown's wait for idle and streaming connections; iOS allows a backgrounded app only seconds.
const shutdownGrace = 2 * time.Second

func (s *Server) Shutdown(ctx context.Context) error {
	grace, cancel := context.WithTimeout(ctx, shutdownGrace)
	defer cancel()
	err := s.http.Shutdown(grace)
	if err != nil {
		log.Printf("server: closing connections still open after shutdown grace: %v", err)
		err = s.http.Close()
	}
	s.runCleanups()
	return err
}

// bgGrace caps how long shutdown waits for background tasks to notice it.
const bgGrace = 3 * time.Second

// goBG runs fn in the background as part of the server's lifetime.
func (s *Server) goBG(fn func()) {
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		fn()
	}()
}

func (s *Server) runCleanups() {
	if s.stopLife != nil {
		s.stopLife()
		done := make(chan struct{})
		go func() { s.bg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(bgGrace):
			log.Printf("server: background tasks still running after %s; closing anyway", bgGrace)
		}
		s.stopLife = nil
	}
	for i := len(s.cleanups) - 1; i >= 0; i-- {
		s.cleanups[i]()
	}
	s.cleanups = nil
}

// pruneBrowsedDaily runs a while after startup, so it never slows the first screens, then once a day.
func pruneBrowsedDaily(ctx context.Context, syncer *sync.Syncer, on func() bool) {
	wait := 10 * time.Minute
	for {
		if !sleep.For(ctx, wait) {
			return
		}
		wait = 24 * time.Hour
		if !on() {
			continue
		}
		if n, err := syncer.PruneBrowsed(ctx); err != nil {
			log.Printf("prune browsed titles: %v", err)
		} else if n > 0 {
			log.Printf("prune browsed titles: removed %d", n)
		}
	}
}
