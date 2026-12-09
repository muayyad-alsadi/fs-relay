package local

import (
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"

	"fs-relay/internal/wire"
	"golang.org/x/sys/unix"
)

// resolve turns relative paths into inodes in one call. It is for path-based
// clients, such as the libfuse 2 high-level API, older Python bindings like
// fusepy, and FSKit. fs-relay-bind is inode-based and uses lookup.
//
// Any invalid path fails the whole call with EINVAL. A missing path is not an
// error: its shortest missing prefix is reported in NotFound. A symlink is
// never followed, so a path below one is a gap. The inode of an existing
// entry is the one lookup returns for the same name. Attributes are not
// returned; a caller uses getattr with the inode.
func resolve(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	paths, err := sortedPaths(p.Paths)
	if err != nil {
		return wire.Result{}, wrap("resolve", err)
	}
	return t.withR(func() (wire.Result, error) {
		root, err := t.realNS(p.Namespace)
		if err != nil {
			return wire.Result{}, wrap("resolve", err)
		}
		w := walker{seen: make(map[string]step, 2*len(paths)), root: root, parents: p.WithParents}
		for _, path := range paths {
			if err := w.walk(path); err != nil {
				return wire.Result{}, wrap("resolve", err)
			}
		}
		return w.result(t, p.Namespace), nil
	})
}

// sortedPaths validates every path and returns them in byte order, distinct.
// The caller's slice is not changed. The limit counts the distinct prefixes the
// walk would visit, so a duplicate costs nothing.
func sortedPaths(in []string) ([]string, error) {
	if len(in) == 0 || len(in) > wire.MaxPathVector {
		return nil, syscall.EINVAL
	}
	for _, path := range in {
		if err := checkPath(path); err != nil {
			return nil, err
		}
	}
	out := slices.Clone(in)
	slices.Sort(out)
	out = slices.Compact(out)
	if !withinPrefixLimit(out) {
		return nil, syscall.EINVAL
	}
	return out, nil
}

// withinPrefixLimit reports whether the paths have at most MaxReads distinct
// prefixes, counting those that do not exist.
func withinPrefixLimit(paths []string) bool {
	prefixes := make(map[string]struct{}, wire.MaxReads+1)
	for _, path := range paths {
		for off := 0; off < len(path); {
			end := len(path)
			if i := strings.IndexByte(path[off:], '/'); i >= 0 {
				end = off + i
			}
			prefixes[path[:end]] = struct{}{}
			if len(prefixes) > wire.MaxReads {
				return false
			}
			off = end + 1
		}
	}
	return true
}

// checkPath refuses a path that is not relative or has an empty, dot, or
// dot-dot component, or a NUL. A leading or trailing slash is an empty
// component.
func checkPath(path string) error {
	if !plain(path) {
		return syscall.EINVAL
	}
	return nil
}

// kind is what an Lstat of one prefix found.
type kind uint8

const (
	gone  kind = iota // missing, or below something that is not a directory
	isDir             // a directory: the walk can go below it
	other             // exists, but is not a directory, including a symlink
)

// step is the answer for one distinct prefix. listed marks it for the result.
type step struct {
	kind   kind
	listed bool
	full   string
}

// walker holds one resolve call: each distinct prefix is stat'd once.
type walker struct {
	seen    map[string]step
	missing []string
	root    string
	parents bool
}

// walk visits the prefixes of one path, shortest first. Paths arrive sorted,
// so a path is always visited before any path below it, and its own entry is
// the one that is listed when parents are not asked for.
func (w *walker) walk(path string) error {
	up, parent := isDir, w.root
	for off := 0; off < len(path); {
		end := len(path)
		if i := strings.IndexByte(path[off:], '/'); i >= 0 {
			end = off + i
		}
		s, err := w.visit(path[:end], parent, path[off:end], up, end == len(path))
		if err != nil {
			return err
		}
		if s.kind == gone {
			return nil
		}
		up, parent, off = s.kind, s.full, end+1
	}
	return nil
}

// visit returns what a prefix is, doing the Lstat the first time only.
func (w *walker) visit(prefix, parent, name string, up kind, last bool) (step, error) {
	if s, ok := w.seen[prefix]; ok {
		return s, nil
	}
	if len(w.seen) >= wire.MaxReads {
		return step{}, syscall.EINVAL
	}
	k, full, err := w.stat(parent, name, up)
	if err != nil {
		return step{}, err
	}
	s := step{kind: k, listed: k != gone && (last || w.parents), full: full}
	w.seen[prefix] = s
	if k == gone {
		w.missing = append(w.missing, prefix)
	}
	return s, nil
}

// stat does one Lstat, or none when the prefix is below a non-directory.
// stat checks one name under its parent. The parent is already a directory
// inside the namespace, so confining the single name keeps the result inside.
func (w *walker) stat(parent, name string, up kind) (kind, string, error) {
	if up != isDir {
		return gone, "", nil
	}
	var st unix.Stat_t
	full, err := under(parent, name)
	if err != nil {
		return gone, "", err
	}
	err = unix.Lstat(full, &st)
	if errors.Is(err, syscall.ENOENT) {
		return gone, "", nil
	}
	if err != nil {
		return gone, "", err
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		return isDir, full, nil
	}
	return other, full, nil
}

// result lists what exists, sorted, with the inode of each from assign.
func (w *walker) result(t *Tree, ns string) wire.Result {
	n := 0
	for _, s := range w.seen {
		if s.listed {
			n++
		}
	}
	res := wire.Result{}
	if n > 0 {
		res.Paths = make([]string, 0, n)
		for path, s := range w.seen {
			if s.listed {
				res.Paths = append(res.Paths, path)
			}
		}
		slices.Sort(res.Paths)
		res.Inodes = make([]uint64, n)
		for i, path := range res.Paths {
			res.Inodes[i] = t.assign(ns, path)
		}
	}
	slices.Sort(w.missing)
	res.NotFound = w.missing
	return res
}
