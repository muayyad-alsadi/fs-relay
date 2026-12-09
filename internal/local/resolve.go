package local

import (
	"context"
	"errors"
	"path/filepath"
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
		root, err := filepath.EvalSymlinks(filepath.Join(t.root, p.Namespace))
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
// The caller's slice is not changed.
func sortedPaths(in []string) ([]string, error) {
	if len(in) == 0 || len(in) > wire.MaxReads {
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
	if distinctComponents(out) > wire.MaxReads {
		return nil, syscall.EINVAL
	}
	return out, nil
}

// distinctComponents counts the prefixes the walk would visit, whether or not
// they exist. Paths are sorted, so a path shares its leading components with
// the one before it and with no earlier one that the previous does not share.
func distinctComponents(paths []string) int {
	n, prev := 0, ""
	for _, path := range paths {
		n += strings.Count(path, "/") + 1 - sharedComponents(prev, path)
		prev = path
	}
	return n
}

// sharedComponents is how many leading components a and b have in common.
func sharedComponents(a, b string) int {
	n := 0
	for a != "" && b != "" {
		x, restA, _ := strings.Cut(a, "/")
		y, restB, _ := strings.Cut(b, "/")
		if x != y {
			return n
		}
		n, a, b = n+1, restA, restB
	}
	return n
}

// checkPath refuses a path that is not relative or has an empty, dot, or
// dot-dot component, or a NUL. A leading or trailing slash is an empty
// component.
func checkPath(path string) error {
	for rest := path; ; {
		name, more, found := strings.Cut(rest, "/")
		if oneName(name) != nil {
			return syscall.EINVAL
		}
		if !found {
			return nil
		}
		rest = more
	}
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
	up := isDir
	for off := 0; off < len(path); {
		end := len(path)
		if i := strings.IndexByte(path[off:], '/'); i >= 0 {
			end = off + i
		}
		k, err := w.visit(path[:end], up, end == len(path))
		if err != nil {
			return err
		}
		if k == gone {
			return nil
		}
		up, off = k, end+1
	}
	return nil
}

// visit returns what a prefix is, doing the Lstat the first time only.
func (w *walker) visit(prefix string, up kind, last bool) (kind, error) {
	if s, ok := w.seen[prefix]; ok {
		return s.kind, nil
	}
	if len(w.seen) >= wire.MaxReads {
		return gone, syscall.EINVAL
	}
	k, err := w.stat(prefix, up)
	if err != nil {
		return gone, err
	}
	w.seen[prefix] = step{kind: k, listed: k != gone && (last || w.parents)}
	if k == gone {
		w.missing = append(w.missing, prefix)
	}
	return k, nil
}

// stat does one Lstat, or none when the prefix is below a non-directory.
func (w *walker) stat(prefix string, up kind) (kind, error) {
	if up != isDir {
		return gone, nil
	}
	var st unix.Stat_t
	err := unix.Lstat(w.root+"/"+prefix, &st)
	if errors.Is(err, syscall.ENOENT) {
		return gone, nil
	}
	if err != nil {
		return gone, err
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		return isDir, nil
	}
	return other, nil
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
