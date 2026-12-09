package local

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"fs-relay/internal/wire"
)

// resolveFixture makes foo/bar/hammer, foo/bar/real, foo/link (to foo/bar),
// and out (to a directory outside the namespace that holds x).
func resolveFixture(t *testing.T) (*Tree, string) {
	t.Helper()
	tr, dir := newTree(t)
	ns := filepath.Join(dir, "demo")
	outside := t.TempDir()
	for _, p := range []string{filepath.Join(ns, "foo", "bar", "real"), filepath.Join(outside, "x")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ns, "foo", "bar", "hammer"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("bar", filepath.Join(ns, "foo", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ns, "out")); err != nil {
		t.Fatal(err)
	}
	return tr, ns
}

func TestResolveInodeMatchesLookup(t *testing.T) {
	tests := []struct {
		name        string
		resolveLast bool
	}{
		{"resolve then lookup", false},
		{"lookup then resolve", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, _ := resolveFixture(t)
			var res wire.Result
			var look wire.Result
			if tc.resolveLast {
				look = call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "foo"})
				res = call(t, tr, wire.Resolve, wire.Params{Paths: []string{"foo"}})
			} else {
				res = call(t, tr, wire.Resolve, wire.Params{Paths: []string{"foo"}})
				look = call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "foo"})
			}
			if len(res.Inodes) != 1 || res.Inodes[0] != look.Attr.Ino || res.Paths[0] != "foo" {
				t.Fatalf("resolve %+v lookup ino %d", res, look.Attr.Ino)
			}
		})
	}
}

func TestResolveWalk(t *testing.T) {
	tests := []struct {
		name     string
		paths    []string
		parents  bool
		want     []string
		notFound []string
	}{
		{"gap is the shortest missing prefix", []string{"foo/bar/ham", "foo/bar/ham/spam"}, false, nil, []string{"foo/bar/ham"}},
		{"similar name is found", []string{"foo/bar/hammer", "foo/bar/ham"}, false, []string{"foo/bar/hammer"}, []string{"foo/bar/ham"}},
		{"below a symlink is a gap", []string{"foo/link/x"}, false, nil, []string{"foo/link/x"}},
		{"symlink listed with parents", []string{"foo/link/x"}, true, []string{"foo", "foo/link"}, []string{"foo/link/x"}},
		{"symlink itself is found", []string{"foo/link"}, false, []string{"foo/link"}, nil},
		{"outside symlink is not followed", []string{"out/x", "out"}, false, []string{"out"}, []string{"out/x"}},
		{"parents are listed once", []string{"foo/bar/real", "foo/bar/hammer"}, true, []string{"foo", "foo/bar", "foo/bar/hammer", "foo/bar/real"}, nil},
		{"duplicates answered once", []string{"foo", "foo", "foo"}, false, []string{"foo"}, nil},
		{"a path below a file is a gap", []string{"foo/bar/real/x"}, false, nil, []string{"foo/bar/real/x"}},
		{"byte order, prefix first", []string{"foo/bar", "foo", "foo/bar/real"}, false, []string{"foo", "foo/bar", "foo/bar/real"}, nil},
		{"byte order with a dot sibling", []string{"foo/bar", "foo.c"}, true, []string{"foo", "foo/bar"}, []string{"foo.c"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, _ := resolveFixture(t)
			got := call(t, tr, wire.Resolve, wire.Params{Paths: tc.paths, WithParents: tc.parents})
			if !slices.Equal(got.Paths, tc.want) || !slices.Equal(got.NotFound, tc.notFound) || len(got.Inodes) != len(got.Paths) {
				t.Fatalf("paths %v inodes %v notfound %v", got.Paths, got.Inodes, got.NotFound)
			}
			for i, path := range got.Paths {
				if got.Inodes[i] != tr.assign("demo", path) {
					t.Fatalf("%s: inode %d is not the one assign gives", path, got.Inodes[i])
				}
			}
		})
	}
}

func TestResolveOrderDoesNotMatter(t *testing.T) {
	tr, _ := resolveFixture(t)
	a := call(t, tr, wire.Resolve, wire.Params{Paths: []string{"foo/bar", "foo", "foo/bar/ham"}})
	b := call(t, tr, wire.Resolve, wire.Params{Paths: []string{"foo", "foo/bar", "foo/bar/ham"}})
	if !slices.Equal(a.Paths, []string{"foo", "foo/bar"}) || !slices.Equal(a.NotFound, []string{"foo/bar/ham"}) {
		t.Fatalf("unsorted request: %+v", a)
	}
	if !slices.Equal(a.Paths, b.Paths) || !slices.Equal(a.Inodes, b.Inodes) || !slices.Equal(a.NotFound, b.NotFound) {
		t.Fatalf("sorted %+v differs from %+v", b, a)
	}
}

func TestResolveKeepsMapEntryOfGoneFile(t *testing.T) {
	tr, ns := resolveFixture(t)
	first := call(t, tr, wire.Resolve, wire.Params{Paths: []string{"foo/bar/hammer"}})
	if err := os.Remove(filepath.Join(ns, "foo", "bar", "hammer")); err != nil {
		t.Fatal(err)
	}
	gone := call(t, tr, wire.Resolve, wire.Params{Paths: []string{"foo/bar/hammer"}})
	if len(gone.Paths) != 0 || !slices.Equal(gone.NotFound, []string{"foo/bar/hammer"}) {
		t.Fatalf("gone file: %+v", gone)
	}
	if again := tr.assign("demo", "foo/bar/hammer"); again != first.Inodes[0] {
		t.Fatalf("map entry changed: %d then %d", first.Inodes[0], again)
	}
}

func TestResolveRejects(t *testing.T) {
	tooMany := make([]string, wire.MaxReads+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("p%d", i)
	}
	deep := make([]string, wire.MaxReads+1)
	for i := range deep {
		deep[i] = "d"
	}
	tests := []struct {
		name  string
		paths []string
	}{
		{"no paths", nil},
		{"too many paths", tooMany},
		{"dot dot", []string{"a/../b"}},
		{"dot", []string{"a/./b"}},
		{"leading slash", []string{"/a"}},
		{"trailing slash", []string{"a/"}},
		{"empty component", []string{"a//b"}},
		{"empty path", []string{""}},
		{"nul", []string{"a\x00b"}},
		{"one bad path fails the call", []string{"foo", "a//b"}},
		{"too many components", []string{strings.Join(deep, "/")}},
		{"too many distinct components over paths", distinctPaths(wire.MaxReads/2+1, 2)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, _ := resolveFixture(t)
			err := callErr(t, tr, wire.Resolve, wire.Params{Paths: tc.paths})
			if got := errnoOf(t, err); got != syscall.EINVAL {
				t.Fatalf("errno %v, err %v", got, err)
			}
		})
	}
}

// distinctPaths makes n paths of depth components with nothing in common.
func distinctPaths(n, depth int) []string {
	out := make([]string, n)
	for i := range out {
		parts := make([]string, depth)
		for j := range parts {
			parts[j] = fmt.Sprintf("n%d_%d", i, j)
		}
		out[i] = strings.Join(parts, "/")
	}
	return out
}

func TestResolveMaxComponentsAccepted(t *testing.T) {
	tr, _ := resolveFixture(t)
	deep := make([]string, wire.MaxReads)
	for i := range deep {
		deep[i] = "d"
	}
	got := call(t, tr, wire.Resolve, wire.Params{Paths: []string{strings.Join(deep, "/")}})
	if len(got.NotFound) != 1 || got.NotFound[0] != "d" {
		t.Fatalf("%+v", got)
	}
}

func TestResolveDoesNotChangeRequest(t *testing.T) {
	tr, _ := resolveFixture(t)
	in := []string{"foo/bar", "foo", "foo"}
	call(t, tr, wire.Resolve, wire.Params{Paths: in})
	if !slices.Equal(in, []string{"foo/bar", "foo", "foo"}) {
		t.Fatalf("request changed: %v", in)
	}
}

func TestResolveWithRename(t *testing.T) {
	tr, ns := resolveFixture(t)
	for i := 0; i < 8; i++ {
		if err := os.WriteFile(filepath.Join(ns, fmt.Sprintf("f%d", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			from, to := fmt.Sprintf("f%d", i%2), fmt.Sprintf("g%d", i%2)
			if i%4 >= 2 {
				from, to = to, from
			}
			call(t, tr, wire.Rename, wire.Params{Inode: 1, Name: from, NewInode: 1, NewName: to})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			res := call(t, tr, wire.Resolve, wire.Params{Paths: []string{"f0", "f1", "g0", "g1", "f5"}})
			checkParallel(t, tr, res)
		}
	}()
	wg.Wait()
}

// checkParallel fails when the lists are torn, unsorted, or hold an inode the
// map never issued for that path.
func checkParallel(t *testing.T, tr *Tree, res wire.Result) {
	t.Helper()
	if len(res.Paths) != len(res.Inodes) || !slices.IsSorted(res.Paths) || !slices.IsSorted(res.NotFound) {
		t.Errorf("torn result %+v", res)
		return
	}
	for i, path := range res.Paths {
		if got := tr.assign("demo", path); res.Inodes[i] == 0 || res.Inodes[i] > got {
			t.Errorf("%s: inode %d, map has %d", path, res.Inodes[i], got)
		}
	}
}

// BenchmarkResolve compares one resolve of a 32-component path with 32
// lookups walking down the same path.
func BenchmarkResolve(b *testing.B) {
	dir := b.TempDir()
	parts := make([]string, wire.MaxReads)
	for i := range parts {
		parts[i] = fmt.Sprintf("d%d", i)
	}
	deep := strings.Join(parts, "/")
	if err := os.MkdirAll(filepath.Join(dir, "demo", filepath.FromSlash(deep)), 0o755); err != nil {
		b.Fatal(err)
	}
	tr := New(dir)
	b.Cleanup(func() { tr.Close() })
	ctx := b.Context()
	b.Run("resolve", func(b *testing.B) {
		p := wire.Params{Namespace: "demo", Paths: []string{deep}}
		for i := 0; i < b.N; i++ {
			if _, err := tr.Call(ctx, wire.Resolve, p); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("lookup x32", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			ino := uint64(1)
			for _, name := range parts {
				res, err := tr.Call(ctx, wire.Lookup, wire.Params{Namespace: "demo", Inode: ino, Name: name})
				if err != nil {
					b.Fatal(err)
				}
				ino = res.Attr.Ino
			}
		}
	})
}

// TestResolveLimitCountsDistinct: duplicates cost nothing, and a prefix shared
// by paths that sort apart is counted once.
func TestResolveLimitCountsDistinct(t *testing.T) {
	dups := make([]string, wire.MaxReads+1)
	for i := range dups {
		dups[i] = "a"
	}
	interleaved := []string{"a", "a.b", "a/x"}
	for i := range 29 {
		interleaved = append(interleaved, fmt.Sprintf("z%02d", i))
	}
	tests := []struct {
		name  string
		paths []string
		ok    bool
	}{
		{"duplicates of one path", dups, true},
		{"prefix shared across byte order", interleaved, true},
		{"one more distinct prefix", append(slices.Clone(interleaved), "z29"), false},
		{"raw count over the decode bound", make([]string, wire.MaxPathVector+1), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.paths) > wire.MaxPathVector {
				for i := range tc.paths {
					tc.paths[i] = "a"
				}
			}
			tr, _ := resolveFixture(t)
			if tc.ok {
				call(t, tr, wire.Resolve, wire.Params{Paths: tc.paths})
				return
			}
			err := callErr(t, tr, wire.Resolve, wire.Params{Paths: tc.paths})
			if got := errnoOf(t, err); got != syscall.EINVAL {
				t.Fatalf("errno %v, err %v", got, err)
			}
		})
	}
}
