package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

type Config struct {
	ServerName        string
	DataDir           string
	HTTPAddr          string
	SyncAddr          string
	DBPath            string
	JarCacheDir       string
	MediaDir          string
	DownloadsDir      string
	LocalSourceDir    string
	SandboxJarPath    string
	WebUIDir          string
	WebUIEnabled      bool
	WebUIAutoUpdate   bool
	WebUIReleaseRepo  string
	SandboxAddr       string
	SandboxPort       int
	SandboxExtDir     string
	SandboxStorageDir string
	SandboxHeapMB     int
	APIToken          string
	AllowedOrigins    string
	PprofAddr         string

	NovelEnabled         bool
	MetadataBackfill     bool
	SourceDetailsFetch   bool
	MangaBakaImport      bool
	MangaBakaMetered     bool
	IdleTimeoutMin       int
	TrackerPollHours     int
	BackupIntervalHours  int
	BackupRetentionCount int
	PublicURL            string
	AniListClientID      string
	MALClientID          string
	MALClientSecret      string
	CloudflareSolverMode string
	CloudflareSolverURL  string
	ContentFilterLevel   string
	MangaDownloadFormat  string

	// Env-overridden keys with their file values, so overrides are never saved.
	envOverrides map[string]envOverride
}

type envOverride struct {
	Var       string
	FileValue string
}

// overrideFromEnv applies an environment variable to one setting for this run only.
func (c *Config) overrideFromEnv(key, envVar, value string, dst *string) {
	if c.envOverrides == nil {
		c.envOverrides = map[string]envOverride{}
	}
	if _, ok := c.envOverrides[key]; !ok {
		c.envOverrides[key] = envOverride{Var: envVar, FileValue: *dst}
	}
	*dst = value
}

func (c *Config) IdleTimeout() time.Duration {
	if c.IdleTimeoutMin <= 0 {
		return 0
	}
	return time.Duration(c.IdleTimeoutMin) * time.Minute
}

func Defaults() Config {
	return Config{
		ServerName:           "Tsunagu",
		HTTPAddr:             "127.0.0.1:6007",
		SyncAddr:             ":6008",
		DBPath:               "tsunagu.db",
		JarCacheDir:          "jar-cache",
		MediaDir:             "media",
		SandboxJarPath:       "sandbox.jar",
		WebUIAutoUpdate:      true,
		WebUIReleaseRepo:     "moku-project/Moku",
		SandboxAddr:          "localhost:50051",
		SandboxPort:          50051,
		SandboxExtDir:        "sandbox/extensions",
		SandboxStorageDir:    "data/plugin-storage",
		NovelEnabled:         true,
		MetadataBackfill:     true,
		SourceDetailsFetch:   true,
		MangaBakaImport:      runtime.GOOS != "android", // too big a download for a phone
		IdleTimeoutMin:       15,
		TrackerPollHours:     6,
		BackupIntervalHours:  24,
		BackupRetentionCount: 7,
		PublicURL:            "http://localhost:6007",
		AniListClientID:      "49724",
		MALClientID:          "611c821aee93c5e51411bfa86ca32597",
		CloudflareSolverMode: "disabled",
		CloudflareSolverURL:  "http://127.0.0.1:8191",
		ContentFilterLevel:   "moderate",
		MangaDownloadFormat:  "loose",
	}
}

type Options struct {
	ConfigPath string
	DataDir    string
}

func Load(opts Options) (*Config, string, map[string]bool, error) {
	c := Defaults()
	if opts.DataDir != "" {
		c.DataDir = opts.DataDir
	}

	path := opts.ConfigPath
	if path == "" {
		if c.DataDir != "" {
			path = filepath.Join(c.DataDir, "tsunagu.toml")
		} else {
			path = "tsunagu.toml"
		}
	}

	active := map[string]bool{}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		var m map[string]any
		if err := toml.Unmarshal(raw, &m); err != nil {
			return nil, "", nil, fmt.Errorf("parse %s: %w", path, err)
		}
		for _, s := range settings {
			v, ok := m[s.Key]
			if !ok {
				continue
			}
			active[s.Key] = true
			if err := s.set(&c, toString(v)); err != nil {
				return nil, "", nil, fmt.Errorf("%s in %s: %w", s.Key, path, err)
			}
		}
	case os.IsNotExist(err):

	default:
		return nil, "", nil, err
	}

	if addr := os.Getenv("TSUNAGU_ADDR"); addr != "" {
		c.overrideFromEnv("http_addr", "TSUNAGU_ADDR", addr, &c.HTTPAddr)
	}
	if addr, ok := os.LookupEnv("TSUNAGU_SYNC_ADDR"); ok {
		c.overrideFromEnv("sync_addr", "TSUNAGU_SYNC_ADDR", addr, &c.SyncAddr)
	}

	c.rebaseDataDir(opts.DataDir)
	c.applyDataDir(active)
	return &c, path, active, nil
}

// The caller's data dir wins over a saved one; iOS moves the app container on every update.
func (c *Config) rebaseDataDir(dataDir string) {
	if dataDir == "" || c.DataDir == dataDir {
		return
	}
	old := c.DataDir
	c.DataDir = dataDir
	if old == "" {
		return
	}
	for _, p := range []*string{&c.DBPath, &c.JarCacheDir, &c.WebUIDir, &c.MediaDir, &c.DownloadsDir, &c.LocalSourceDir, &c.SandboxExtDir, &c.SandboxStorageDir} {
		if rel, err := filepath.Rel(old, *p); err == nil && filepath.IsAbs(*p) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			*p = filepath.Join(dataDir, rel)
		}
	}
}

func (c *Config) applyDataDir(active map[string]bool) {
	if c.DataDir == "" {
		return
	}
	root := func(key, def, name string, dst *string) {
		if !active[key] && *dst == def {
			*dst = filepath.Join(c.DataDir, name)
		}
	}
	root("db_path", "tsunagu.db", "tsunagu.db", &c.DBPath)
	root("jar_cache_dir", "jar-cache", "jar-cache", &c.JarCacheDir)
	root("media_dir", "media", "media", &c.MediaDir)
	root("sandbox_extensions_dir", "sandbox/extensions", "extensions", &c.SandboxExtDir)
	root("sandbox_storage_dir", "data/plugin-storage", "plugin-storage", &c.SandboxStorageDir)
}

func toString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case int64:
		return fmt.Sprintf("%d", t)
	case float64:
		return fmt.Sprintf("%g", t)
	default:
		return fmt.Sprint(v)
	}
}
