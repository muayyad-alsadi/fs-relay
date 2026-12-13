package local

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"fs-relay/internal/wire"
)

func wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", op, err)
}

func oneName(name string) error {
	if name == "" {
		return wire.ErrParams
	}
	if name == "." || name == ".." || strings.Contains(name, "/") || strings.ContainsRune(name, 0) {
		return syscall.EINVAL
	}
	return nil
}

func joinRel(parent, name string) (string, error) {
	if err := oneName(name); err != nil {
		return "", err
	}
	if parent == "" {
		return name, nil
	}
	return parent + "/" + name, nil
}

// nsDir is the namespace directory. It refuses a namespace that is a file.
func (t *Tree) nsDir(ns string) (string, error) {
	dir := filepath.Join(t.root, ns)
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return "", syscall.ENOTDIR
	}
	return dir, nil
}

// under joins rel below dir and refuses a rel that is absolute or climbs out.
// It is the one place a relative path becomes a filesystem path; abs and the
// resolve walker both go through it.
func under(dir, rel string) (string, error) {
	if strings.HasPrefix(rel, "/") || rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/../") || strings.HasSuffix(rel, "/..") {
		return "", syscall.EINVAL
	}
	if rel == "" {
		return dir, nil
	}
	if plain(rel) {
		return dir + "/" + rel, nil
	}
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if !inside(dir, full) {
		return "", syscall.EINVAL
	}
	return full, nil
}

// plain reports whether rel has only real names: no empty, dot, or dot-dot
// component. Such a path joins below dir by concatenation, so it needs no
// Clean and cannot leave dir.
func plain(rel string) bool {
	for rest := rel; ; {
		name, more, found := strings.Cut(rest, "/")
		if oneName(name) != nil {
			return false
		}
		if !found {
			return true
		}
		rest = more
	}
}

// realNS is the namespace directory with symlinks resolved.
func (t *Tree) realNS(ns string) (string, error) {
	dir, err := t.nsDir(ns)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

func (t *Tree) abs(ns, rel string) (string, error) {
	dir, err := t.nsDir(ns)
	if err != nil {
		return "", err
	}
	full, err := under(dir, rel)
	if err != nil {
		return "", err
	}
	if parentDir := filepath.Dir(full); full != dir && parentDir != dir {
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", err
		}
		realParent, err := filepath.EvalSymlinks(parentDir)
		if err != nil {
			return "", err
		}
		if !inside(realDir, realParent) {
			return "", syscall.EINVAL
		}
	}
	return full, nil
}

func inside(root, full string) bool {
	rel, err := filepath.Rel(root, full)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func child(t *Tree, ns string, parent uint64, name string) (rel, abs string, err error) {
	parentRel, err := t.relOf(ns, parent)
	if err != nil {
		return "", "", err
	}
	rel, err = joinRel(parentRel, name)
	if err != nil {
		return "", "", err
	}
	abs, err = t.abs(ns, rel)
	return rel, abs, err
}

// childKey is child with rel as the inode map keys it: the stored
// spelling, on a volume that finds one file by many spellings.
func childKey(t *Tree, ns string, parent uint64, name string) (rel, abs string, err error) {
	rel, abs, err = child(t, ns, parent, name)
	return storedRel(rel, abs), abs, err
}

// FileETag returns a strong HTTP ETag for info that changes on content writes,
// renames, and mtime restorations by including dev, ino, size, mtime, and ctime.
func FileETag(info os.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		u := unixStat(st)
		return fmt.Sprintf(`"%x-%x-%x-%x-%x"`,
			uint64(st.Dev), uint64(st.Ino), u.Size, u.Mtim.Nano(), u.Ctim.Nano())
	}
	return fmt.Sprintf(`"%x-%x"`, info.Size(), info.ModTime().UnixNano())
}

// OpenReadOnly opens a regular file inside namespace ns at relative slash-path
// rel for read-only streaming, refusing directories, non-regular files, and
// escapes outside data/<ns>.
func (t *Tree) OpenReadOnly(ns, rel string) (*os.File, os.FileInfo, error) {
	nsRoot, err := t.openNSRoot(ns)
	if err != nil {
		return nil, nil, err
	}
	defer nsRoot.Close()
	if rel == "" || rel == "." || strings.ContainsRune(rel, 0) {
		return nil, nil, syscall.EINVAL
	}
	if _, err := under(filepath.Join(t.root, ns), rel); err != nil {
		return nil, nil, err
	}
	f, err := nsRoot.OpenFile(filepath.FromSlash(rel), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, mapRootOpenErr(err)
	}
	info, err := statRegular(f)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

func (t *Tree) openNSRoot(ns string) (*os.Root, error) {
	if err := wire.CheckNS(ns); err != nil {
		return nil, err
	}
	dataRoot, err := os.OpenRoot(t.root)
	if err != nil {
		return nil, err
	}
	defer dataRoot.Close()
	nsInfo, err := openNoFollowDir(dataRoot, ns)
	if err != nil {
		return nil, err
	}
	return openVerifiedRoot(dataRoot, ns, nsInfo)
}

func openNoFollowDir(dataRoot *os.Root, ns string) (os.FileInfo, error) {
	nsFD, err := dataRoot.OpenFile(ns, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, syscall.ENOTDIR
		}
		return nil, mapRootOpenErr(err)
	}
	defer nsFD.Close()
	info, err := nsFD.Stat()
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, syscall.ENOTDIR
	}
	return info, nil
}

func openVerifiedRoot(dataRoot *os.Root, ns string, want os.FileInfo) (*os.Root, error) {
	nsRoot, err := dataRoot.OpenRoot(ns)
	if err != nil {
		return nil, mapRootOpenErr(err)
	}
	got, err := nsRoot.Stat(".")
	if err != nil || !os.SameFile(want, got) {
		_ = nsRoot.Close()
		if err != nil {
			return nil, err
		}
		return nil, syscall.EINVAL
	}
	return nsRoot, nil
}

func statRegular(f *os.File) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, syscall.EISDIR
	}
	if !info.Mode().IsRegular() {
		return nil, syscall.EINVAL
	}
	return info, nil
}

func mapRootOpenErr(err error) error {
	if errors.Is(err, syscall.EXDEV) {
		return syscall.EINVAL
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return err
	}
	return syscall.EINVAL
}
