package rest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/backup"
	"tsunagu/backend/internal/config"
	"tsunagu/backend/internal/imports"
)

// MihonImportHandler keeps an uploaded Mihon backup with the others and opens an import of it for review.
type MihonImportHandler struct {
	Dir string
	Im  *imports.Service
}

func (h *MihonImportHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file field", http.StatusBadRequest)
		return
	}
	defer file.Close()

	if !strings.HasSuffix(strings.ToLower(header.Filename), ".tachibk") {
		http.Error(w, "expected a .tachibk file", http.StatusBadRequest)
		return
	}
	if err := os.MkdirAll(h.Dir, 0o755); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	dest := filepath.Join(h.Dir, "import-"+time.Now().Format("20060102-150405")+".tachibk")
	out, err := os.Create(dest)
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	_, err = io.Copy(out, file)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dest)
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}

	job, err := h.Im.StartMihon(r.Context(), dest, filepath.Base(header.Filename))
	if err != nil {
		os.Remove(dest)
		status := http.StatusInternalServerError
		if errors.Is(err, imports.ErrNotMihon) {
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": strconv.FormatInt(job.ID, 10)})
}

// DatabaseRestoreHandler stages a database snapshot to replace this one on next start.
type DatabaseRestoreHandler struct {
	Cfg *config.Store
}

func (h *DatabaseRestoreHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Cached-page libraries run to hundreds of MB; stream the part instead of buffering a form.
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			http.Error(w, "missing file field", http.StatusBadRequest)
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		err = backup.Stage(r.Context(), h.Cfg.Config().DBPath, part)
		part.Close()
		switch {
		case errors.Is(err, backup.ErrNotTsunagu), errors.Is(err, backup.ErrNewer):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case err != nil:
			http.Error(w, fmt.Sprintf("restore failed: %v", err), http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"restartRequired": true})
		}
		return
	}
}
