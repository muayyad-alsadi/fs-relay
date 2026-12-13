package local

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// storedRel returns rel with its last name spelled as the volume stores
// it. APFS and HFS+ find "Foo" for "foo", and the NFD form of a name for
// its NFC form, so one file has many spellings; the inode map keys on the
// stored one. A missing file, or one with more than one hard link, keeps
// rel: F_GETPATH could name another link.
func storedRel(rel, abs string) string {
	name, ok := storedName(abs)
	if !ok {
		return rel
	}
	parent, _ := splitRel(rel)
	return childRel(parent, name)
}

// storedPath is storedRel for each name of a path relative to the
// namespace, so "dir/file" becomes "Dir/file" when the volume stores
// "Dir". Lookup keys each name the same way, one step at a time. The
// caller has seen each parent as a directory, not a link.
func (t *Tree) storedPath(ns, rel string) string {
	dir, err := t.nsDir(ns)
	if err != nil {
		return rel
	}
	out := ""
	for _, name := range strings.Split(rel, "/") {
		next := childRel(out, name)
		abs, err := under(dir, next)
		if err != nil {
			return rel
		}
		out = storedRel(next, abs)
	}
	return out
}

// storedName returns the last name of abs as fcntl(F_GETPATH) gives it.
// O_EVTONLY opens any file without read access; O_SYMLINK opens a link,
// not its target.
func storedName(abs string) (string, bool) {
	fd, err := unix.Open(abs, unix.O_EVTONLY|unix.O_SYMLINK|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", false
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return "", false
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR && st.Nlink > 1 {
		return "", false
	}
	full, err := fdPath(fd)
	if err != nil {
		return "", false
	}
	return filepath.Base(full), true
}
