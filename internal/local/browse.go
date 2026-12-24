package local

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"fs-relay/internal/wire"
)

const (
	// uploadPrefix starts the name of a file that is still arriving.
	uploadPrefix = ".fs-relay-upload-"
	// uploadStep is how many bytes are copied between checks of the context.
	uploadStep = 4 << 20
	nameChunk  = 512
)

// The kinds of a DirItem.
const (
	KindFile  = "file"
	KindDir   = "dir"
	KindLink  = "link"
	KindOther = "other"
)

// DirItem is one row of a listing for people. It has no protocol inode.
type DirItem struct {
	Name  string
	Kind  string
	Size  int64
	MTime time.Time
}

// Namespaces lists the directories under the data root that a mount can name.
func (t *Tree) Namespaces() ([]string, error) {
	entries, err := os.ReadDir(t.root)
	if err != nil {
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && wire.CheckNS(e.Name()) == nil {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// ReadDirRel lists up to limit names of the directory rel that sort after
// the name after. next is the after of the following page, or empty at the
// end. It assigns no inode, so browsing does not grow the inode map.
func (t *Tree) ReadDirRel(ns, rel, after string, limit int) (items []DirItem, next string, err error) {
	if limit < 1 {
		return nil, "", syscall.EINVAL
	}
	root, err := t.openDirRoot(ns, rel)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	names, err := namesAfter(root, after, limit+1)
	if err != nil {
		return nil, "", err
	}
	if len(names) > limit {
		names = names[:limit]
		next = names[limit-1]
	}
	items, err = statItems(root, names)
	return items, next, err
}

// openDirRoot opens the directory rel of a namespace one name at a time. It
// refuses a symlink, because a mount knows a directory by its real path.
func (t *Tree) openDirRoot(ns, rel string) (*os.Root, error) {
	root, err := t.openNSRoot(ns)
	if err != nil || rel == "" {
		return root, err
	}
	for name := range strings.SplitSeq(rel, "/") {
		parent := root
		if err = oneName(name); err == nil {
			root, err = openChildDir(parent, name)
		}
		_ = parent.Close()
		if err != nil {
			return nil, err
		}
	}
	return root, nil
}

// namesAfter returns the first n names after after, sorted. It scans the
// whole directory and holds at most a few times n names.
func namesAfter(root *os.Root, after string, n int) ([]string, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var kept []string
	for {
		chunk, err := f.Readdirnames(nameChunk)
		for _, name := range chunk {
			if name > after {
				kept = append(kept, name)
			}
		}
		if len(kept) > 2*n {
			kept = firstNames(kept, n)
		}
		if errors.Is(err, io.EOF) {
			return firstNames(kept, n), nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func firstNames(names []string, n int) []string {
	slices.Sort(names)
	return names[:min(n, len(names))]
}

// statItems stats each name and leaves out one that is already gone.
func statItems(root *os.Root, names []string) ([]DirItem, error) {
	items := make([]DirItem, 0, len(names))
	for _, name := range names {
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		items = append(items, DirItem{Name: name, Kind: kindOf(info.Mode()), Size: info.Size(), MTime: info.ModTime()})
	}
	return items, nil
}

func kindOf(mode fs.FileMode) string {
	switch mode.Type() {
	case 0:
		return KindFile
	case fs.ModeDir:
		return KindDir
	case fs.ModeSymlink:
		return KindLink
	default:
		return KindOther
	}
}

// WriteFileRel stores r as the file name in the directory dir and returns
// what mounts must drop. The name appears only when every byte is stored.
// flags is 0 to replace a file, or wire.RenameNoReplace to refuse one.
func (t *Tree) WriteFileRel(ctx context.Context, ns, dir, name string, r io.Reader, flags uint32) ([]wire.Change, error) {
	if err := oneName(name); err != nil {
		return nil, err
	}
	if flags&^wire.RenameNoReplace != 0 {
		return nil, syscall.EINVAL
	}
	root, err := t.openDirRoot(ns, dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	mode, err := uploadMode(root, name, flags)
	if err != nil {
		return nil, err
	}
	tmp := uploadPrefix + rand.Text()
	if err := spool(ctx, root, tmp, r, mode); err != nil {
		return nil, err
	}
	changes, err := t.publishUpload(root, ns, dir, tmp, name, flags)
	if err != nil {
		_ = root.Remove(tmp)
		return nil, err
	}
	return changes, nil
}

// uploadMode is the permission of the new file: that of the file it
// replaces, or 0644 before the umask. It refuses a hopeless upload before
// the bytes arrive; the rename checks again.
func uploadMode(root *os.Root, name string, flags uint32) (os.FileMode, error) {
	info, err := root.Lstat(name)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return 0o644, nil
	case err != nil:
		return 0, err
	case flags&wire.RenameNoReplace != 0:
		return 0, syscall.EEXIST
	case info.IsDir():
		return 0, syscall.EISDIR
	case info.Mode().IsRegular():
		return info.Mode().Perm(), nil
	default:
		return 0o644, nil
	}
}

// spool stores r in the new file tmp. It holds no lock of the tree, so a
// slow sender does not stop a mount. A failure leaves no file.
func spool(ctx context.Context, root *os.Root, tmp string, r io.Reader, mode os.FileMode) error {
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	err = copySteps(ctx, f, r)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}

func copySteps(ctx context.Context, f *os.File, r io.Reader) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := io.CopyN(f, r, uploadStep)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// publishUpload gives tmp its final name under the tree's write lock, by the
// rules of rename: a replaced file loses its inode.
func (t *Tree) publishUpload(root *os.Root, ns, dir, tmp, name string, flags uint32) ([]wire.Change, error) {
	t.op.Lock()
	defer t.op.Unlock()
	if err := t.stillAt(root, ns, dir); err != nil {
		return nil, err
	}
	dirRel := dir
	if dir != "" {
		dirRel = t.storedPath(ns, dir)
	}
	dirAbs := filepath.Join(t.root, ns, dir)
	newRel, newAbs := childRel(dirRel, name), filepath.Join(dirAbs, name)
	oldRel := storedRel(newRel, newAbs)
	if err := renameAt(filepath.Join(dirAbs, tmp), newAbs, flags); err != nil {
		return nil, err
	}
	changes := t.replaced(ns, storedRel(newRel, newAbs))
	if oldRel != newRel {
		changes = append(changes, t.replaced(ns, oldRel)...)
	}
	return changes, nil
}

// stillAt refuses an upload whose directory was moved while it arrived.
func (t *Tree) stillAt(root *os.Root, ns, dir string) error {
	now, err := t.openDirRoot(ns, dir)
	if err != nil {
		return err
	}
	defer now.Close()
	want, err := root.Stat(".")
	if err != nil {
		return err
	}
	got, err := now.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(want, got) {
		return syscall.ESTALE
	}
	return nil
}

// replaced forgets the inode of rel and reports the change. A directory with
// no inode is in no mount's cache, so it reports nothing.
func (t *Tree) replaced(ns, rel string) []wire.Change {
	t.forget(ns, rel)
	parentRel, name := splitRel(rel)
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.ns[ns]
	if st == nil {
		return nil
	}
	return oneChange(st.byPath[parentRel], name)
}
