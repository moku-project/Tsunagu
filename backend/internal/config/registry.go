package config

import (
	"fmt"
	"strconv"
	"strings"
)

type Kind string

const (
	KindBootstrap Kind = "BOOTSTRAP"
	KindRuntime   Kind = "RUNTIME"
)

type ValType string

const (
	TypeBool   ValType = "BOOL"
	TypeInt    ValType = "INT"
	TypeString ValType = "STRING"
)

type Scope string

const (
	ScopeLive           Scope = "LIVE"
	ScopeSandboxRestart Scope = "SANDBOX_RESTART"
	ScopeFullRestart    Scope = "FULL_RESTART"
)

type Setting struct {
	Key      string
	Kind     Kind
	Type     ValType
	Scope    Scope
	Editable bool
	Desc     string
	get      func(*Config) string
	set      func(*Config, string) error
}

func (s Setting) Get(c *Config) string          { return s.get(c) }
func (s Setting) Set(c *Config, v string) error { return s.set(c, v) }

func Settings() []Setting { return settings }

func Lookup(key string) (Setting, bool) {
	s, ok := byKey[key]
	return s, ok
}

func DefaultString(key string) string {
	d := Defaults()
	if s, ok := byKey[key]; ok {
		return s.get(&d)
	}
	return ""
}

func strGet(f func(*Config) *string) func(*Config) string {
	return func(c *Config) string { return *f(c) }
}
func strSet(f func(*Config) *string) func(*Config, string) error {
	return func(c *Config, v string) error { *f(c) = strings.TrimSpace(v); return nil }
}
func boolGet(f func(*Config) *bool) func(*Config) string {
	return func(c *Config) string {
		if *f(c) {
			return "true"
		}
		return "false"
	}
}
func boolSet(f func(*Config) *bool) func(*Config, string) error {
	return func(c *Config, v string) error {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("expected true/false, got %q", v)
		}
		*f(c) = b
		return nil
	}
}
func intGet(f func(*Config) *int) func(*Config) string {
	return func(c *Config) string { return strconv.Itoa(*f(c)) }
}
func intSet(min int, f func(*Config) *int) func(*Config, string) error {
	return func(c *Config, v string) error {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("expected an integer, got %q", v)
		}
		if n < min {
			return fmt.Errorf("must be >= %d", min)
		}
		*f(c) = n
		return nil
	}
}
func enumSet(f func(*Config) *string, allowed ...string) func(*Config, string) error {
	return func(c *Config, v string) error {
		v = strings.ToLower(strings.TrimSpace(v))
		for _, a := range allowed {
			if v == a {
				*f(c) = v
				return nil
			}
		}
		return fmt.Errorf("expected one of %s, got %q", strings.Join(allowed, "/"), v)
	}
}

const (
	editable    = true
	notEditable = false
)

var settings = []Setting{

	{"data_dir", KindBootstrap, TypeString, ScopeFullRestart, notEditable, "Root directory for the DB, caches, extensions and downloads. Set via --data-dir.", strGet(func(c *Config) *string { return &c.DataDir }), strSet(func(c *Config) *string { return &c.DataDir })},
	{"db_path", KindBootstrap, TypeString, ScopeFullRestart, notEditable, "SQLite database file.", strGet(func(c *Config) *string { return &c.DBPath }), strSet(func(c *Config) *string { return &c.DBPath })},
	{"http_addr", KindBootstrap, TypeString, ScopeFullRestart, notEditable, "Address the HTTP API binds to. 127.0.0.1 keeps it on this machine; use :6007 to reach it from other devices (set a password first). TSUNAGU_ADDR overrides it.", strGet(func(c *Config) *string { return &c.HTTPAddr }), strSet(func(c *Config) *string { return &c.HTTPAddr })},
	{"sync_addr", KindBootstrap, TypeString, ScopeFullRestart, notEditable, "Address other Moku devices pair and sync with. It serves only pairing and sync, never the rest of the API, and is advertised on the local network. Empty turns it off. TSUNAGU_SYNC_ADDR overrides it.", strGet(func(c *Config) *string { return &c.SyncAddr }), strSet(func(c *Config) *string { return &c.SyncAddr })},
	{"api_token", KindRuntime, TypeString, ScopeFullRestart, notEditable, "Require this bearer token on API requests when set.", strGet(func(c *Config) *string { return &c.APIToken }), strSet(func(c *Config) *string { return &c.APIToken })},
	{"allowed_origins", KindRuntime, TypeString, ScopeFullRestart, notEditable, "Extra browser origins allowed to use the API, comma-separated (e.g. https://moku.example.com). Localhost and the desktop app are always allowed.", strGet(func(c *Config) *string { return &c.AllowedOrigins }), strSet(func(c *Config) *string { return &c.AllowedOrigins })},
	{"sandbox_jar_path", KindRuntime, TypeString, ScopeFullRestart, notEditable, "Path to sandbox.jar. A bundled launcher may override this at runtime.", strGet(func(c *Config) *string { return &c.SandboxJarPath }), strSet(func(c *Config) *string { return &c.SandboxJarPath })},

	{"webui_dir", KindRuntime, TypeString, ScopeFullRestart, notEditable, "Your own Moku WebUI build to serve instead of the one Tsunagu downloads; Tsunagu never updates it. Packages that ship a WebUI set TSUNAGU_WEBUI_DIR, which this overrides. Empty = download and update it automatically.", strGet(func(c *Config) *string { return &c.WebUIDir }), strSet(func(c *Config) *string { return &c.WebUIDir })},
	{"webui_release_repo", KindRuntime, TypeString, ScopeFullRestart, notEditable, "GitHub repo (owner/name) whose releases the automatic WebUI comes from, e.g. a fork of Moku.", strGet(func(c *Config) *string { return &c.WebUIReleaseRepo }), strSet(func(c *Config) *string { return &c.WebUIReleaseRepo })},
	{"webui_enabled", KindRuntime, TypeBool, ScopeLive, editable, "Serve the Moku WebUI at /, so any browser can use this server. Tsunagu downloads it from Moku's releases unless webui_dir names your own build.", boolGet(func(c *Config) *bool { return &c.WebUIEnabled }), boolSet(func(c *Config) *bool { return &c.WebUIEnabled })},
	{"webui_auto_update", KindRuntime, TypeBool, ScopeLive, editable, "Check for a newer Moku WebUI daily and install it. Doesn't apply to a webui_dir build.", boolGet(func(c *Config) *bool { return &c.WebUIAutoUpdate }), boolSet(func(c *Config) *bool { return &c.WebUIAutoUpdate })},

	{"server_name", KindRuntime, TypeString, ScopeLive, editable, "Name apps show for this server, e.g. Home or Living Room.", strGet(func(c *Config) *string { return &c.ServerName }), strSet(func(c *Config) *string { return &c.ServerName })},
	{"public_url", KindRuntime, TypeString, ScopeFullRestart, editable, "Externally reachable base URL (OAuth callbacks, image links).", strGet(func(c *Config) *string { return &c.PublicURL }), strSet(func(c *Config) *string { return &c.PublicURL })},
	{"media_dir", KindRuntime, TypeString, ScopeFullRestart, editable, "Where covers, downloads and other media are stored. Move existing files yourself before changing.", strGet(func(c *Config) *string { return &c.MediaDir }), strSet(func(c *Config) *string { return &c.MediaDir })},
	{"jar_cache_dir", KindRuntime, TypeString, ScopeFullRestart, editable, "Where downloaded extension jars are cached.", strGet(func(c *Config) *string { return &c.JarCacheDir }), strSet(func(c *Config) *string { return &c.JarCacheDir })},
	{"downloads_dir", KindRuntime, TypeString, ScopeLive, editable, "Where downloaded chapters and episodes are stored. Empty = media_dir. Change via the app to migrate existing files.", strGet(func(c *Config) *string { return &c.DownloadsDir }), strSet(func(c *Config) *string { return &c.DownloadsDir })},
	{"local_source_dir", KindRuntime, TypeString, ScopeLive, editable, "Where hand-added local manga/anime/novels are read from. Empty = media_dir/local. Change via the app to migrate existing files.", strGet(func(c *Config) *string { return &c.LocalSourceDir }), strSet(func(c *Config) *string { return &c.LocalSourceDir })},
	{"novel_enabled", KindRuntime, TypeBool, ScopeSandboxRestart, editable, "Load light-novel extensions in the sandbox.", boolGet(func(c *Config) *bool { return &c.NovelEnabled }), boolSet(func(c *Config) *bool { return &c.NovelEnabled })},
	{"metadata_backfill", KindRuntime, TypeBool, ScopeFullRestart, editable, "Auto-match library items against AniList on startup.", boolGet(func(c *Config) *bool { return &c.MetadataBackfill }), boolSet(func(c *Config) *bool { return &c.MetadataBackfill })},
	{"source_details_fetch", KindRuntime, TypeBool, ScopeLive, editable, "Fetch details for titles a source lists but nobody has opened, so they get genres and descriptions. Paced per source.", boolGet(func(c *Config) *bool { return &c.SourceDetailsFetch }), boolSet(func(c *Config) *bool { return &c.SourceDetailsFetch })},
	{"mangabaka_import", KindRuntime, TypeBool, ScopeLive, editable, "Every 30 days, download the MangaBaka database (about 200 MB), match your comics and novels against it for genres and tags, then delete it. Skipped on metered connections and when the connection is too slow to finish in 5 minutes.", boolGet(func(c *Config) *bool { return &c.MangaBakaImport }), boolSet(func(c *Config) *bool { return &c.MangaBakaImport })},
	{"mangabaka_import_metered", KindRuntime, TypeBool, ScopeLive, editable, "Let the MangaBaka download run on metered connections, such as phone hotspots and capped plans.", boolGet(func(c *Config) *bool { return &c.MangaBakaMetered }), boolSet(func(c *Config) *bool { return &c.MangaBakaMetered })},
	{"idle_timeout_minutes", KindRuntime, TypeInt, ScopeFullRestart, editable, "Stop the sandbox after this many idle minutes (0 = never).", intGet(func(c *Config) *int { return &c.IdleTimeoutMin }), intSet(0, func(c *Config) *int { return &c.IdleTimeoutMin })},
	{"tracker_poll_hours", KindRuntime, TypeInt, ScopeFullRestart, editable, "How often background tracker sync runs, in hours (0 = never).", intGet(func(c *Config) *int { return &c.TrackerPollHours }), intSet(0, func(c *Config) *int { return &c.TrackerPollHours })},
	{"backup_interval_hours", KindRuntime, TypeInt, ScopeFullRestart, editable, "How often an automatic database backup is taken, in hours (0 = never).", intGet(func(c *Config) *int { return &c.BackupIntervalHours }), intSet(0, func(c *Config) *int { return &c.BackupIntervalHours })},
	{"backup_retention_count", KindRuntime, TypeInt, ScopeFullRestart, editable, "How many automatic backups to keep before pruning the oldest.", intGet(func(c *Config) *int { return &c.BackupRetentionCount }), intSet(1, func(c *Config) *int { return &c.BackupRetentionCount })},
	{"anilist_client_id", KindRuntime, TypeString, ScopeFullRestart, editable, "AniList OAuth client id.", strGet(func(c *Config) *string { return &c.AniListClientID }), strSet(func(c *Config) *string { return &c.AniListClientID })},
	{"mal_client_id", KindRuntime, TypeString, ScopeFullRestart, editable, "MyAnimeList OAuth client id.", strGet(func(c *Config) *string { return &c.MALClientID }), strSet(func(c *Config) *string { return &c.MALClientID })},
	{"mal_client_secret", KindRuntime, TypeString, ScopeFullRestart, editable, "MyAnimeList OAuth client secret (PKCE flow leaves this empty).", strGet(func(c *Config) *string { return &c.MALClientSecret }), strSet(func(c *Config) *string { return &c.MALClientSecret })},
	{"sandbox_addr", KindRuntime, TypeString, ScopeFullRestart, editable, "Loopback address the extension sandbox listens on.", strGet(func(c *Config) *string { return &c.SandboxAddr }), strSet(func(c *Config) *string { return &c.SandboxAddr })},
	{"sandbox_port", KindRuntime, TypeInt, ScopeFullRestart, editable, "Loopback port the extension sandbox listens on.", intGet(func(c *Config) *int { return &c.SandboxPort }), intSet(1, func(c *Config) *int { return &c.SandboxPort })},
	{"sandbox_extensions_dir", KindRuntime, TypeString, ScopeFullRestart, editable, "Directory holding installed extension jars. Move existing files yourself before changing.", strGet(func(c *Config) *string { return &c.SandboxExtDir }), strSet(func(c *Config) *string { return &c.SandboxExtDir })},
	{"sandbox_storage_dir", KindRuntime, TypeString, ScopeFullRestart, editable, "Per-extension key/value storage directory. Move existing files yourself before changing.", strGet(func(c *Config) *string { return &c.SandboxStorageDir }), strSet(func(c *Config) *string { return &c.SandboxStorageDir })},
	{"sandbox_heap_mb", KindRuntime, TypeInt, ScopeSandboxRestart, editable, "JVM heap for the sandbox in MB (0 = JVM default).", intGet(func(c *Config) *int { return &c.SandboxHeapMB }), intSet(0, func(c *Config) *int { return &c.SandboxHeapMB })},
	{"pprof_addr", KindRuntime, TypeString, ScopeFullRestart, editable, "Expose net/http/pprof on this address when set, e.g. localhost:6060.", strGet(func(c *Config) *string { return &c.PprofAddr }), strSet(func(c *Config) *string { return &c.PprofAddr })},
	{"content_filter_level", KindRuntime, TypeString, ScopeLive, editable, "Hide explicit content from lists: strict (all) / moderate (allows gore) / unrestricted.", strGet(func(c *Config) *string { return &c.ContentFilterLevel }), enumSet(func(c *Config) *string { return &c.ContentFilterLevel }, "strict", "moderate", "unrestricted")},
	{"manga_download_format", KindRuntime, TypeString, ScopeLive, editable, "How newly downloaded manga chapters are stored on disk: loose (individual image files) / cbz (one .cbz archive per chapter).", strGet(func(c *Config) *string { return &c.MangaDownloadFormat }), enumSet(func(c *Config) *string { return &c.MangaDownloadFormat }, "loose", "cbz")},
	{"cloudflare_solver_mode", KindRuntime, TypeString, ScopeLive, editable, "Cloudflare bypass: disabled / external / managed.", strGet(func(c *Config) *string { return &c.CloudflareSolverMode }), enumSet(func(c *Config) *string { return &c.CloudflareSolverMode }, "disabled", "external", "managed")},
	{"cloudflare_solver_url", KindRuntime, TypeString, ScopeLive, editable, "FlareSolverr URL for external mode, e.g. http://127.0.0.1:8191.", strGet(func(c *Config) *string { return &c.CloudflareSolverURL }), strSet(func(c *Config) *string { return &c.CloudflareSolverURL })},
}

var byKey = func() map[string]Setting {
	m := make(map[string]Setting, len(settings))
	for _, s := range settings {
		m[s.Key] = s
	}
	return m
}()
