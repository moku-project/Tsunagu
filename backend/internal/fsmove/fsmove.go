// Package fsmove moves a folder of the user's media to another folder
// without ever deleting a file whose copy it hasn't checked.
//
// Paths are compared by file identity (os.SameFile), not by string: a
// symlink, a different letter case on a case-insensitive disk, or a mapped
// drive and its UNC path all name the same folder through a different
// string, and treating them as two folders makes a move copy a library onto
// itself and then delete it.
package fsmove

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Relation says how two folders relate on disk.
type Relation int

const (
	Separate Relation = iota
	Same              // the two paths are one folder
	Nested            // one folder is inside the other
)

// Relate compares a and b by identity. b need not exist yet: its nearest
// existing ancestor stands in for it, so a new folder created inside a (or
// through a symlink into a) is reported as Nested.
func Relate(a, b string) (Relation, error) {
	absA, err := filepath.Abs(a)
	if err != nil {
		return Separate, err
	}
	absB, err := filepath.Abs(b)
	if err != nil {
		return Separate, err
	}
	absA, absB = filepath.Clean(absA), filepath.Clean(absB)
	if absA == absB {
		return Same, nil
	}
	if lexicallyInside(absA, absB) || lexicallyInside(absB, absA) {
		return Nested, nil
	}

	infoA, errA := os.Stat(absA)
	infoB, errB := os.Stat(absB)
	if errA == nil && errB == nil && os.SameFile(infoA, infoB) {
		return Same, nil
	}
	if errA == nil && hasAncestor(absB, infoA) {
		return Nested, nil
	}
	if errB == nil && hasAncestor(absA, infoB) {
		return Nested, nil
	}
	return Separate, nil
}

// hasAncestor reports whether any existing strict ancestor of p, or p itself
// when it doesn't exist yet, is the folder described by dir.
func hasAncestor(p string, dir os.FileInfo) bool {
	cur := p
	if _, err := os.Stat(cur); err == nil {
		cur = filepath.Dir(cur)
	}
	for {
		if info, err := os.Stat(cur); err == nil && os.SameFile(info, dir) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func lexicallyInside(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Progress is called after each file is copied and checked.
type Progress func(files, bytes int64)

// Copied lists the source files whose copy was checked, which are the only
// ones it is safe to delete.
type Copied struct {
	Files []string
	Bytes int64
}

// CopyTree copies every file under src to the same place under dst. A file
// already at the destination is reused only when its size, modification time
// and content match; otherwise it is copied again. Each copy is written to a
// temporary name, read back and compared with the source by SHA-256 before it
// takes its final name.
func CopyTree(ctx context.Context, src, dst string, progress Progress) (Copied, error) {
	var out Copied
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil // symlinks, sockets, ...: left where they are
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := copyChecked(p, target, info); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		out.Files = append(out.Files, p)
		out.Bytes += info.Size()
		if progress != nil {
			progress(int64(len(out.Files)), out.Bytes)
		}
		return nil
	})
	return out, err
}

// ErrSameFile means a source and its destination are one file on disk.
var ErrSameFile = errors.New("source and destination are the same file")

func copyChecked(src, dst string, info os.FileInfo) error {
	if st, err := os.Stat(dst); err == nil {
		if os.SameFile(st, info) {
			return ErrSameFile
		}
		if st.Size() == info.Size() && st.ModTime().Equal(info.ModTime()) {
			same, err := sameContent(src, dst)
			if err != nil {
				return err
			}
			if same {
				return nil
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	sum, err := copyFile(src, dst+".part")
	if err != nil {
		_ = os.Remove(dst + ".part")
		return err
	}
	got, size, err := hashFile(dst + ".part")
	if err != nil || size != info.Size() || !bytes.Equal(got, sum) {
		_ = os.Remove(dst + ".part")
		if err == nil {
			err = fmt.Errorf("copy doesn't match the original")
		}
		return err
	}
	_ = os.Chtimes(dst+".part", info.ModTime(), info.ModTime())
	return os.Rename(dst+".part", dst)
}

func copyFile(src, dst string) ([]byte, error) {
	in, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(out, io.TeeReader(in, h)); err != nil {
		out.Close()
		return nil, err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return nil, err
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

func hashFile(p string) ([]byte, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return h.Sum(nil), n, err
}

func sameContent(a, b string) (bool, error) {
	ha, na, err := hashFile(a)
	if err != nil {
		return false, err
	}
	hb, nb, err := hashFile(b)
	if err != nil {
		return false, err
	}
	return na == nb && bytes.Equal(ha, hb), nil
}

// RemoveCopied deletes the given source files, then every folder under root
// (and root itself) left empty. Files it wasn't given, such as ones added
// while the copy ran, stay where they are.
func RemoveCopied(root string, files []string) error {
	var errs []error
	for _, f := range files {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	// Deepest first, so a parent is empty by the time it's tried.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		_ = os.Remove(d) // fails, harmlessly, on a folder that still has files
	}
	return errors.Join(errs...)
}
