package localsource

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"tsunagu/backend/internal/fsmove"
)

type RelocateResult struct {
	MovedFiles int64
	MovedBytes int64
	NewPath    string
}

// Relocate points the scanner at a new local-source directory, optionally copying files.
func (s *Scanner) Relocate(newPath string, migrate bool) (RelocateResult, error) {
	trimmed := strings.TrimSpace(newPath)
	if trimmed == "" {
		trimmed = filepath.Join(s.mediaDir, "local")
	}
	newAbs, err := filepath.Abs(trimmed)
	if err != nil {
		return RelocateResult{}, fmt.Errorf("resolve path: %w", err)
	}
	cur := filepath.Clean(s.LocalDir())
	rel, err := fsmove.Relate(cur, newAbs)
	if err != nil {
		return RelocateResult{}, fmt.Errorf("compare paths: %w", err)
	}
	switch rel {
	case fsmove.Same:
		return RelocateResult{NewPath: newAbs}, nil
	case fsmove.Nested:
		return RelocateResult{}, fmt.Errorf("new local source path must not be nested inside the current one")
	}
	if err := os.MkdirAll(newAbs, 0o755); err != nil {
		return RelocateResult{}, fmt.Errorf("create %s: %w", newAbs, err)
	}
	probe := filepath.Join(newAbs, ".tsunagu-write-test")
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return RelocateResult{}, fmt.Errorf("path not writable: %w", err)
	}
	_ = os.Remove(probe)

	res := RelocateResult{NewPath: newAbs}
	if migrate {
		if info, statErr := os.Stat(cur); statErr == nil && info.IsDir() {
			copied, cpErr := fsmove.CopyTree(context.Background(), cur, newAbs, nil)
			res.MovedFiles = int64(len(copied.Files))
			res.MovedBytes = copied.Bytes
			if cpErr != nil {
				// Nothing is deleted: the old folder stays the library.
				return res, fmt.Errorf("copy local source files: %w", cpErr)
			}
			if err := fsmove.RemoveCopied(cur, copied.Files); err != nil {
				return res, fmt.Errorf("remove old local source files: %w", err)
			}
		}
	}

	s.SetLocalDir(newAbs)
	return res, nil
}
