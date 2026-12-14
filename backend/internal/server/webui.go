package server

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"

	"tsunagu/backend/internal/config"
	"tsunagu/backend/internal/webui"
)

const minWebUIVersion = "0.15.2"

func newWebUI(store *config.Store, version string) *webui.Manager {
	cfg := store.Config()
	custom := cfg.WebUIDir
	pkgDir := os.Getenv("TSUNAGU_WEBUI_DIR")
	if custom == "" {
		custom = pkgDir
	}
	var pkgDefault atomic.Bool
	if pkgDir != "" && custom == pkgDir {
		if eff, err := store.Get(context.Background(), "webui_enabled"); err == nil && eff.Source == config.SourceDefault {
			pkgDefault.Store(true)
		}
	}

	m := webui.New(webui.Options{
		Root:       filepath.Join(cfg.DataDir, "webui"),
		CustomDir:  custom,
		Repo:       cfg.WebUIReleaseRepo,
		MinVersion: minWebUIVersion,
		Enabled:    func() bool { return store.Config().WebUIEnabled || pkgDefault.Load() },
		AutoUpdate: func() bool { return store.Config().WebUIAutoUpdate },
		UserAgent:  Name + "/" + version,
	})
	store.OnChange("webui_enabled", func(ctx context.Context) {
		pkgDefault.Store(false) // an explicit choice now overrides the package default
		m.Reconfigure(ctx)
	})
	store.OnChange("webui_auto_update", m.Reconfigure)

	switch st := m.Status(); {
	case st.Error != "":
		log.Printf("webui: %s", st.Error)
	case custom != "" && st.Enabled:
		log.Printf("webui: serving the build in %s", custom)
	case st.Enabled:
		log.Printf("webui: serving the managed WebUI from %s", filepath.Join(cfg.DataDir, "webui"))
	}
	return m
}
