package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"fs-relay/internal/wire"
)

func do(t *testing.T, steps ...error) {
	t.Helper()
	if err := errors.Join(steps...); err != nil {
		t.Fatal(err)
	}
}

func upload(tr *Tree, dir, name, body string, flags uint32) ([]wire.Change, error) {
	return tr.WriteFileRel(context.Background(), "demo", dir, name, strings.NewReader(body), flags)
}

// noTemps fails when an upload left its temporary file in dir.
func noTemps(t *testing.T, dir string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(dir, uploadPrefix+"*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("left over %q %v", left, err)
	}
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("%s = %q %v, want %q", path, b, err, want)
	}
}

func TestNamespaces(t *testing.T) {
	tr, root := newTree(t)
	do(t,
		os.Mkdir(filepath.Join(root, "beta"), 0o755),
		os.Mkdir(filepath.Join(root, "bad name"), 0o755),
		os.WriteFile(filepath.Join(root, "plain"), nil, 0o644),
		os.Symlink("demo", filepath.Join(root, "link")),
		tr.Lock(),
	)
	got, err := tr.Namespaces()
	if err != nil || !slices.Equal(got, []string{"beta", "demo"}) {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestReadDirRelKinds(t *testing.T) {
	tr, root := newTree(t)
	sub := filepath.Join(root, "demo", "sub")
	do(t,
		os.MkdirAll(filepath.Join(sub, "d"), 0o755),
		os.WriteFile(filepath.Join(sub, "f"), []byte("abc"), 0o644),
		os.Symlink("f", filepath.Join(sub, "l")),
		syscall.Mkfifo(filepath.Join(sub, "p"), 0o600),
	)
	items, next, err := tr.ReadDirRel("demo", "sub", "", 10)
	if err != nil || next != "" {
		t.Fatalf("next %q %v", next, err)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Name+":"+it.Kind)
		if it.MTime.IsZero() {
			t.Fatalf("no time on %s", it.Name)
		}
	}
	if want := []string{"d:dir", "f:file", "l:link", "p:other"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if items[1].Size != 3 {
		t.Fatalf("size %d", items[1].Size)
	}
}

func TestReadDirRelPages(t *testing.T) {
	for _, tc := range []struct{ files, limit, pages int }{
		{files: 0, limit: 7, pages: 1},
		{files: 7, limit: 7, pages: 1},
		{files: 8, limit: 7, pages: 2},
		{files: 1500, limit: 100, pages: 15},
	} {
		t.Run(fmt.Sprintf("%d by %d", tc.files, tc.limit), func(t *testing.T) {
			tr, root := newTree(t)
			var want []string
			for i := range tc.files {
				name := fmt.Sprintf("f%05d", i)
				do(t, os.WriteFile(filepath.Join(root, "demo", name), nil, 0o644))
				want = append(want, name)
			}
			got, pages := readPages(t, tr, tc.limit)
			if pages != tc.pages || !slices.Equal(got, want) {
				t.Fatalf("%d pages, %d names", pages, len(got))
			}
			if n := len(tr.ns); n != 0 {
				t.Fatalf("browsing made %d inode maps", n)
			}
		})
	}
}

func readPages(t *testing.T, tr *Tree, limit int) (names []string, pages int) {
	t.Helper()
	after := ""
	for {
		items, next, err := tr.ReadDirRel("demo", "", after, limit)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, it := range items {
			names = append(names, it.Name)
		}
		if next == "" {
			return names, pages
		}
		after = next
	}
}

func TestBrowseRefusesPaths(t *testing.T) {
	tr, root := newTree(t)
	demo := filepath.Join(root, "demo")
	do(t,
		os.Mkdir(filepath.Join(demo, "real"), 0o755),
		os.Mkdir(filepath.Join(root, "other"), 0o755),
		os.WriteFile(filepath.Join(demo, "file"), nil, 0o644),
		os.Symlink("real", filepath.Join(demo, "inside")),
		os.Symlink("../other", filepath.Join(demo, "outside")),
		syscall.Mkfifo(filepath.Join(demo, "pipe"), 0o600),
	)
	for _, tc := range []struct {
		name, ns, dir string
		want          error
	}{
		{name: "missing namespace", ns: "nope", want: os.ErrNotExist},
		{name: "bad namespace", ns: "../demo", want: wire.ErrParams},
		{name: "climbs", ns: "demo", dir: "..", want: syscall.EINVAL},
		{name: "climbs inside", ns: "demo", dir: "real/../../other", want: syscall.EINVAL},
		{name: "absolute", ns: "demo", dir: "/real", want: wire.ErrParams},
		{name: "empty name", ns: "demo", dir: "real//x", want: wire.ErrParams},
		{name: "nul", ns: "demo", dir: "a\x00b", want: syscall.EINVAL},
		{name: "link inside", ns: "demo", dir: "inside", want: syscall.ENOTDIR},
		{name: "link outside", ns: "demo", dir: "outside", want: syscall.ENOTDIR},
		{name: "file", ns: "demo", dir: "file", want: syscall.ENOTDIR},
		{name: "fifo", ns: "demo", dir: "pipe", want: syscall.ENOTDIR},
		{name: "missing", ns: "demo", dir: "gone", want: os.ErrNotExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := tr.ReadDirRel(tc.ns, tc.dir, "", 10); !errors.Is(err, tc.want) {
				t.Fatalf("list = %v, want %v", err, tc.want)
			}
			_, err := tr.WriteFileRel(context.Background(), tc.ns, tc.dir, "x", strings.NewReader("x"), 0)
			if !errors.Is(err, tc.want) {
				t.Fatalf("write = %v, want %v", err, tc.want)
			}
		})
	}
	for _, dir := range []string{"other", "demo/real"} {
		if names, err := os.ReadDir(filepath.Join(root, dir)); err != nil || len(names) != 0 {
			t.Fatalf("%s holds %v %v", dir, names, err)
		}
	}
}

func TestWriteFileRelRefusesNames(t *testing.T) {
	tr, root := newTree(t)
	do(t,
		os.Mkdir(filepath.Join(root, "demo", "dir"), 0o755),
		os.WriteFile(filepath.Join(root, "demo", "old"), []byte("old"), 0o644),
	)
	for _, tc := range []struct {
		name, file string
		flags      uint32
		want       error
	}{
		{name: "empty", file: "", want: wire.ErrParams},
		{name: "dot", file: ".", want: syscall.EINVAL},
		{name: "dot dot", file: "..", want: syscall.EINVAL},
		{name: "slash", file: "a/b", want: syscall.EINVAL},
		{name: "climbs", file: "../x", want: syscall.EINVAL},
		{name: "nul", file: "a\x00", want: syscall.EINVAL},
		{name: "too long", file: strings.Repeat("n", 300), want: syscall.ENAMETOOLONG},
		{name: "directory", file: "dir", want: syscall.EISDIR},
		{name: "exists", file: "old", flags: wire.RenameNoReplace, want: syscall.EEXIST},
		{name: "unknown flag", file: "x", flags: 1 << 9, want: syscall.EINVAL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := upload(tr, "", tc.file, "new", tc.flags); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			noTemps(t, filepath.Join(root, "demo"))
			wantFile(t, filepath.Join(root, "demo", "old"), "old")
		})
	}
}

func TestWriteFileRelStores(t *testing.T) {
	tr, root := newTree(t)
	demo := filepath.Join(root, "demo")
	outside := filepath.Join(root, "outside")
	do(t,
		os.WriteFile(outside, []byte("safe"), 0o644),
		os.WriteFile(filepath.Join(demo, "secret"), []byte("old"), 0o600),
		os.Symlink(outside, filepath.Join(demo, "link")),
	)
	for _, tc := range []struct {
		name  string
		flags uint32
	}{
		{name: "new", flags: wire.RenameNoReplace},
		{name: "secret"},
		{name: "link"},
	} {
		if _, err := upload(tr, "", tc.name, "body", tc.flags); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		wantFile(t, filepath.Join(demo, tc.name), "body")
	}
	wantFile(t, outside, "safe")
	info, err := os.Stat(filepath.Join(demo, "secret"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", info.Mode(), err)
	}
	noTemps(t, demo)
}

func TestWriteFileRelCutUpload(t *testing.T) {
	tr, root := newTree(t)
	demo := filepath.Join(root, "demo")
	do(t, os.WriteFile(filepath.Join(demo, "f"), []byte("old"), 0o644))
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	cut := io.MultiReader(strings.NewReader("half"), iotest.ErrReader(io.ErrUnexpectedEOF))
	for _, tc := range []struct {
		name string
		ctx  context.Context
		body io.Reader
		want error
	}{
		{name: "cut", ctx: context.Background(), body: cut, want: io.ErrUnexpectedEOF},
		{name: "canceled", ctx: canceled, body: strings.NewReader("x"), want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tr.WriteFileRel(tc.ctx, "demo", "", "f", tc.body, 0); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			wantFile(t, filepath.Join(demo, "f"), "old")
			noTemps(t, demo)
		})
	}
}

func TestWriteFileRelRace(t *testing.T) {
	tr, root := newTree(t)
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			_, errs[i] = upload(tr, "", "one", fmt.Sprint(i), wire.RenameNoReplace)
		})
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, syscall.EEXIST):
			t.Fatal(err)
		}
	}
	if won != 1 {
		t.Fatalf("%d uploads won", won)
	}
	noTemps(t, filepath.Join(root, "demo"))
}

// TestSlowUploadBlocksNobody holds an upload open, uses the tree, and moves
// the target directory away.
func TestSlowUploadBlocksNobody(t *testing.T) {
	for _, tc := range []struct {
		name string
		move bool
		want error
	}{
		{name: "stays"},
		{name: "moved", move: true, want: syscall.ESTALE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, root := newTree(t)
			call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "in"})
			body, send := io.Pipe()
			done := make(chan error, 1)
			go func() {
				_, err := tr.WriteFileRel(context.Background(), "demo", "in", "slow", body, 0)
				done <- err
			}()
			if _, err := io.WriteString(send, "first"); err != nil {
				t.Fatal(err)
			}
			useTree(t, tr, tc.move)
			do(t, send.Close())
			if err := <-done; !errors.Is(err, tc.want) {
				t.Fatalf("upload %v, want %v", err, tc.want)
			}
			noTemps(t, filepath.Join(root, "demo", "in"))
			noTemps(t, filepath.Join(root, "demo", "away"))
		})
	}
}

func useTree(t *testing.T, tr *Tree, move bool) {
	t.Helper()
	used := make(chan error, 1)
	go func() {
		var err error
		if move {
			_, err = tr.Call(context.Background(), wire.Rename, wire.Params{Namespace: "demo", Inode: 1, Name: "in", NewInode: 1, NewName: "away"})
		}
		_, mkErr := tr.Call(context.Background(), wire.Mkdir, wire.Params{Namespace: "demo", Inode: 1, Name: "in2"})
		if move {
			_, inErr := tr.Call(context.Background(), wire.Mkdir, wire.Params{Namespace: "demo", Inode: 1, Name: "in"})
			mkErr = errors.Join(mkErr, inErr)
		}
		used <- errors.Join(err, mkErr)
	}()
	select {
	case err := <-used:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the upload blocks other calls")
	}
}

func TestWriteFileRelChanges(t *testing.T) {
	tr, root := newTree(t)
	do(t, os.Mkdir(filepath.Join(root, "demo", "unseen"), 0o755))
	sub := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "sub"}).Attr.Ino
	for _, tc := range []struct {
		dir  string
		want []wire.Change
	}{
		{dir: "", want: []wire.Change{{Parent: 1, Name: "f"}}},
		{dir: "sub", want: []wire.Change{{Parent: sub, Name: "f"}}},
		{dir: "unseen"},
	} {
		got, err := upload(tr, tc.dir, "f", "x", 0)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("%q: got %+v %v, want %+v", tc.dir, got, err, tc.want)
		}
	}
	old := call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "f"}).Attr
	if _, err := upload(tr, "", "f", "longer", 0); err != nil {
		t.Fatal(err)
	}
	now := call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "f"}).Attr
	if now.Ino == old.Ino || now.Size != 6 {
		t.Fatalf("old %+v, now %+v", old, now)
	}
}
