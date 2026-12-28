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

// ErrLeftBehind means a failed upload could not remove its temporary file.
var ErrLeftBehind = errors.New("temporary upload file left behind")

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

// Upload says where WriteFileRel puts a file. Flags is 0 to replace a file,
// or wire.RenameNoReplace to refuse one.
type Upload struct {
	NS, Dir, Name string
	Flags         uint32
}

// WriteFileRel stores r in the file that up names and returns what mounts
// must drop. The name appears only when every byte is stored.
// Mounts must drop the changes also when it returns an error.
func (t *Tree) WriteFileRel(ctx context.Context, up Upload, r io.Reader) (changes []wire.Change, err error) {
	if err := oneName(up.Name); err != nil {
		return nil, err
	}
	if up.Flags&^wire.RenameNoReplace != 0 {
		return nil, syscall.EINVAL
	}
	d, err := t.enterUploadDir(up.NS, up.Dir)
	if err != nil {
		return nil, err
	}
	defer d.root.Close()
	mode, err := uploadMode(d.root, up.Name, up.Flags)
	if err != nil {
		return nil, err
	}
	tmp := uploadPrefix + rand.Text()
	f, err := d.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return nil, err
	}
	wantInfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		changes, cleanErr := t.discard(d, tmp, nil)
		return changes, errors.Join(err, cleanErr)
	}
	if err = spool(ctx, f, r); err == nil {
		changes, err = t.publishUpload(ctx, d, tmp, wantInfo, up)
	}
	if err == nil {
		return changes, nil
	}
	changes, cleanErr := t.discard(d, tmp, wantInfo)
	return changes, errors.Join(err, cleanErr)
}

// uploadDir is the directory of one upload. rel is spelled as the volume
// stores it. ino follows the directory when a mount renames it.
type uploadDir struct {
	root *os.Root
	ns   string
	rel  string
	ino  uint64
}

func (t *Tree) enterUploadDir(ns, dir string) (uploadDir, error) {
	t.op.RLock()
	defer t.op.RUnlock()
	root, err := t.openDirRoot(ns, dir)
	if err != nil {
		return uploadDir{}, err
	}
	rel := dir
	if dir != "" {
		rel = t.storedPath(ns, dir)
	}
	return uploadDir{root: root, ns: ns, rel: rel, ino: t.assign(ns, rel)}, nil
}

// sameStaging verifies that tmp still refers to the same file created for this upload.
func sameStaging(root *os.Root, tmp string, want os.FileInfo) error {
	if want == nil {
		return nil
	}
	got, err := root.Lstat(tmp)
	if err != nil {
		return err
	}
	if !os.SameFile(want, got) {
		return syscall.ESTALE
	}
	return nil
}

func (t *Tree) leftBehindErr(d uploadDir, tmp string, err error) error {
	dir, relErr := t.relOf(d.ns, d.ino)
	if relErr != nil {
		dir = d.rel
	}
	return fmt.Errorf("%w: %s: %w", ErrLeftBehind, childRel(dir, tmp), err)
}

// discard removes the temporary file of a failed upload when it still matches want.
func (t *Tree) discard(d uploadDir, tmp string, want os.FileInfo) ([]wire.Change, error) {
	t.op.Lock()
	defer t.op.Unlock()
	if err := sameStaging(d.root, tmp, want); err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESTALE) {
			return nil, nil
		}
		return nil, t.leftBehindErr(d, tmp, err)
	}
	if err := d.root.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, t.leftBehindErr(d, tmp, err)
	}
	return t.forgetTemp(d, tmp), nil
}

// forgetTemp drops the inode that a listing gave to the temporary file. It
// reports the name only then, because no other mount can know it.
func (t *Tree) forgetTemp(d uploadDir, tmp string) []wire.Change {
	dir, err := t.relOf(d.ns, d.ino)
	if err != nil {
		return nil
	}
	rel := childRel(dir, tmp)
	if !t.known(d.ns, rel) {
		return nil
	}
	t.forget(d.ns, rel)
	return oneChange(d.ino, tmp)
}

// uploadMode is the permission of the new file: that of the file it
// replaces, or 0644 before the umask. It refuses a hopeless upload before
// the bytes arrive; publishUpload checks again.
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

// spool stores r in f and closes f. It holds no lock of the tree, so a slow
// sender does not stop a mount.
func spool(ctx context.Context, f *os.File, r io.Reader) error {
	err := copySteps(ctx, f, r)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func copySteps(ctx context.Context, f *os.File, r io.Reader) error {
	for {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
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
func (t *Tree) publishUpload(ctx context.Context, d uploadDir, tmp string, want os.FileInfo, up Upload) ([]wire.Change, error) {
	t.op.Lock()
	defer t.op.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	if err := t.stillAt(d); err != nil {
		return nil, err
	}
	if err := sameStaging(d.root, tmp, want); err != nil {
		return nil, err
	}
	if err := keepMode(d.root, tmp, up.Name); err != nil {
		return nil, err
	}
	dirAbs := filepath.Join(t.root, d.ns, d.rel)
	newRel, newAbs := childRel(d.rel, up.Name), filepath.Join(dirAbs, up.Name)
	oldRel := storedRel(newRel, newAbs)
	if err := renameAt(filepath.Join(dirAbs, tmp), newAbs, up.Flags); err != nil {
		return nil, err
	}
	changes := t.replaced(d, storedRel(newRel, newAbs))
	if oldRel != newRel {
		changes = append(changes, t.replaced(d, oldRel)...)
	}
	return append(changes, t.forgetTemp(d, tmp)...), nil
}

// keepMode gives tmp the permission bits that the replaced file has now. A
// mount may have changed them during the upload, and the umask cut them.
func keepMode(root *os.Root, tmp, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	return root.Chmod(tmp, info.Mode().Perm())
}

// stillAt refuses an upload whose directory was moved while it arrived.
func (t *Tree) stillAt(d uploadDir) error {
	if rel, err := t.relOf(d.ns, d.ino); err != nil || rel != d.rel {
		return syscall.ESTALE
	}
	now, err := t.openDirRoot(d.ns, d.rel)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return syscall.ESTALE
	}
	if err != nil {
		return err
	}
	defer now.Close()
	want, err := d.root.Stat(".")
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

// replaced forgets the inode of rel, a name in d, and reports the change.
func (t *Tree) replaced(d uploadDir, rel string) []wire.Change {
	t.forget(d.ns, rel)
	_, name := splitRel(rel)
	return oneChange(d.ino, name)
}
