package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

func newTree(t *testing.T) (*Tree, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	tr := New(dir)
	t.Cleanup(func() { tr.Close() })
	return tr, dir
}

func call(t *testing.T, tr *Tree, method string, p wire.Params) wire.Result {
	t.Helper()
	p.Namespace = "demo"
	res, err := tr.Call(context.Background(), method, p)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return res
}

func callErr(t *testing.T, tr *Tree, method string, p wire.Params) error {
	t.Helper()
	if p.Namespace == "" {
		p.Namespace = "demo"
	}
	_, err := tr.Call(context.Background(), method, p)
	if err == nil {
		t.Fatalf("%s: want error", method)
	}
	return err
}

func errnoOf(t *testing.T, err error) syscall.Errno {
	t.Helper()
	var n syscall.Errno
	if !errors.As(err, &n) {
		t.Fatalf("not errno: %v", err)
	}
	return n
}

func TestReadsSkipsWhatItCannotTake(t *testing.T) {
	tr, _ := newTree(t)
	small := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	call(t, tr, wire.Write, wire.Params{Fh: small.Fh, Data: []byte("hi")})
	call(t, tr, wire.Release, wire.Params{Fh: small.Fh})
	big := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "b", Mode: 0o644, Flags: syscall.O_RDWR})
	call(t, tr, wire.Write, wire.Params{Fh: big.Fh, Data: make([]byte, wire.MaxPrefetch+1)})
	call(t, tr, wire.Release, wire.Params{Fh: big.Fh})
	got := call(t, tr, wire.Reads, wire.Params{Inodes: []uint64{small.Attr.Ino, big.Attr.Ino, 99}})
	if len(got.Blobs) != 1 || got.Blobs[0].Inode != small.Attr.Ino || string(got.Blobs[0].Data) != "hi" {
		t.Fatalf("blobs %+v", got.Blobs)
	}
	err := callErr(t, tr, wire.Reads, wire.Params{Inodes: make([]uint64, wire.MaxReadBatch+1)})
	if !errors.Is(err, wire.ErrParams) {
		t.Fatalf("reads: %v", err)
	}
}

func TestAppendWritesAtSentOffset(t *testing.T) {
	tr, _ := newTree(t)
	file := call(t, tr, wire.Create, wire.Params{
		Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_WRONLY | wire.OpenAppend,
	})
	call(t, tr, wire.Write, wire.Params{Fh: file.Fh, Offset: 0, Data: []byte("hello")})
	call(t, tr, wire.Write, wire.Params{Fh: file.Fh, Offset: 5, Data: []byte("!")})
	call(t, tr, wire.Release, wire.Params{Fh: file.Fh})
	rd := call(t, tr, wire.Read, wire.Params{Inode: file.Attr.Ino, Size: 16})
	if string(rd.Data) != "hello!" {
		t.Fatalf("read %q", rd.Data)
	}
}

func TestCopyFileRange(t *testing.T) {
	tr, _ := newTree(t)
	src := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "src", Mode: 0o644, Flags: syscall.O_RDWR})
	call(t, tr, wire.Write, wire.Params{Fh: src.Fh, Data: []byte("abcdef")})
	dst := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "dst", Mode: 0o644, Flags: syscall.O_RDWR})

	byFH := call(t, tr, wire.CopyFileRange, wire.Params{Fh: src.Fh, Offset: 1, Size: 3, FhOut: dst.Fh})
	if byFH.Written != 3 {
		t.Fatalf("by fh written %d", byFH.Written)
	}
	byIno := call(t, tr, wire.CopyFileRange, wire.Params{
		Inode: src.Attr.Ino, Size: 6, FhOut: dst.Fh, OffsetOut: 3,
	})
	if byIno.Written != 6 {
		t.Fatalf("by inode written %d", byIno.Written)
	}
	rd := call(t, tr, wire.Read, wire.Params{Fh: dst.Fh, Size: 16})
	if string(rd.Data) != "bcdabcdef" {
		t.Fatalf("dst %q", rd.Data)
	}

	err := callErr(t, tr, wire.CopyFileRange, wire.Params{Fh: src.Fh, Size: 1, FhOut: dst.Fh, Flags: 1})
	if errnoOf(t, err) != syscall.EINVAL {
		t.Fatalf("flags: %v", err)
	}
	same := callErr(t, tr, wire.CopyFileRange, wire.Params{Fh: src.Fh, Size: 2, FhOut: src.Fh, OffsetOut: 1})
	if errnoOf(t, same) != syscall.EINVAL {
		t.Fatalf("overlap in one file: %v", same)
	}
	if got := call(t, tr, wire.Read, wire.Params{Fh: src.Fh, Size: 16}); string(got.Data) != "abcdef" {
		t.Fatalf("src after the refused overlap %q", got.Data)
	}
	err = callErr(t, tr, wire.CopyFileRange, wire.Params{Fh: src.Fh, Size: 1, FhOut: 99})
	if errnoOf(t, err) != syscall.EBADF {
		t.Fatalf("fh: %v", err)
	}
	err = callErr(t, tr, wire.CopyFileRange, wire.Params{Inode: src.Attr.Ino, Size: 1})
	if !errors.Is(err, wire.ErrParams) {
		t.Fatalf("missing fh_out: %v", err)
	}

	past := call(t, tr, wire.CopyFileRange, wire.Params{Inode: src.Attr.Ino, Offset: 4, Size: 100, FhOut: dst.Fh})
	if past.Written != 2 {
		t.Fatalf("short %d", past.Written)
	}
	got := tr.Changed(wire.CopyFileRange, wire.Params{Namespace: "demo", FhOut: dst.Fh})
	want := []wire.Change{{Parent: 1, Name: "dst"}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("changed %+v", got)
	}
}

func TestReleaseWritesThenCloses(t *testing.T) {
	tr, _ := newTree(t)
	file := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	call(t, tr, wire.Release, wire.Params{Fh: file.Fh, Data: []byte("hi")})
	rd := call(t, tr, wire.Read, wire.Params{Inode: file.Attr.Ino, Size: 8})
	if string(rd.Data) != "hi" {
		t.Fatalf("read %q", rd.Data)
	}
	err := callErr(t, tr, wire.Release, wire.Params{Fh: file.Fh})
	if errnoOf(t, err) != syscall.EBADF {
		t.Fatalf("second release %v", err)
	}
}

func TestReaddirsBatchesChildDirectories(t *testing.T) {
	tr, _ := newTree(t)
	sub := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "sub", Mode: 0o755})
	call(t, tr, wire.Create, wire.Params{Inode: sub.Attr.Ino, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	got := call(t, tr, wire.Readdirs, wire.Params{Inodes: []uint64{1, sub.Attr.Ino, 99}})
	if len(got.Listings) != 2 {
		t.Fatalf("listings %d", len(got.Listings))
	}
	if got.Listings[0].Inode != 1 || len(got.Listings[0].Entries) != 1 || got.Listings[0].Entries[0].Name != "sub" {
		t.Fatalf("root %+v", got.Listings[0])
	}
	if got.Listings[1].Entries[0].Name != "a" || got.Listings[1].Entries[0].Mode&syscall.S_IFMT != syscall.S_IFREG {
		t.Fatalf("child %+v", got.Listings[1].Entries)
	}
	err := callErr(t, tr, wire.Readdirs, wire.Params{Inodes: make([]uint64, wire.MaxReads+1)})
	if !errors.Is(err, wire.ErrParams) {
		t.Fatalf("bound %v", err)
	}
}

func TestReadByInode(t *testing.T) {
	tr, _ := newTree(t)
	file := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	call(t, tr, wire.Write, wire.Params{Fh: file.Fh, Data: []byte("hi")})
	call(t, tr, wire.Release, wire.Params{Fh: file.Fh})
	rd := call(t, tr, wire.Read, wire.Params{Inode: file.Attr.Ino, Size: 8})
	if string(rd.Data) != "hi" {
		t.Fatalf("read %q", rd.Data)
	}
}

func TestSession(t *testing.T) {
	tr, _ := newTree(t)
	sub := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "sub", Mode: 0o755})
	file := call(t, tr, wire.Create, wire.Params{Inode: sub.Attr.Ino, Name: "hello", Mode: 0o644, Flags: syscall.O_RDWR})
	body := []byte("hi")
	wr := call(t, tr, wire.Write, wire.Params{Fh: file.Fh, Data: body})
	if wr.Written != uint32(len(body)) {
		t.Fatalf("written %d", wr.Written)
	}
	rd := call(t, tr, wire.Read, wire.Params{Fh: file.Fh, Size: 8})
	if string(rd.Data) != "hi" {
		t.Fatalf("read %q", rd.Data)
	}
	call(t, tr, wire.Flush, wire.Params{Fh: file.Fh})
	call(t, tr, wire.Fsync, wire.Params{Fh: file.Fh})
	dirIno := sub.Attr.Ino
	fileIno := file.Attr.Ino
	call(t, tr, wire.Rename, wire.Params{Inode: 1, Name: "sub", NewInode: 1, NewName: "dir"})
	got := call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "dir"})
	if got.Attr.Ino != dirIno {
		t.Fatalf("dir ino %d want %d", got.Attr.Ino, dirIno)
	}
	child := call(t, tr, wire.Lookup, wire.Params{Inode: dirIno, Name: "hello"})
	if child.Attr.Ino != fileIno {
		t.Fatalf("file ino %d want %d", child.Attr.Ino, fileIno)
	}
	ents := call(t, tr, wire.Readdir, wire.Params{Inode: dirIno})
	if len(ents.Entries) != 1 || ents.Entries[0].Ino != fileIno || ents.Entries[0].Size != 2 {
		t.Fatalf("readdir %+v", ents.Entries)
	}
	raw, err := wire.MarshalResult(ents)
	if err != nil {
		t.Fatal(err)
	}
	back, err := wire.DecodeResponse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if back.Entries[0].Ino != fileIno || back.Entries[0].Size != 2 {
		t.Fatalf("dirent wire %+v", back.Entries[0])
	}
	again := call(t, tr, wire.Readdir, wire.Params{Inode: dirIno})
	if again.Entries[0].Ino != fileIno {
		t.Fatalf("ino changed")
	}
	sz := call(t, tr, wire.Setattr, wire.Params{Inode: fileIno, Valid: wire.SetSize, Size: 1})
	if sz.Attr.Size != 1 {
		t.Fatalf("size %d", sz.Attr.Size)
	}
	link := call(t, tr, wire.Symlink, wire.Params{Inode: 1, Name: "link", Target: "dir/hello"})
	target := call(t, tr, wire.Readlink, wire.Params{Inode: link.Attr.Ino})
	if target.Target != "dir/hello" {
		t.Fatalf("target %q", target.Target)
	}
	dh := call(t, tr, wire.Opendir, wire.Params{Inode: 1})
	call(t, tr, wire.Releasedir, wire.Params{Fh: dh.Fh})
	call(t, tr, wire.Release, wire.Params{Fh: file.Fh})
	call(t, tr, wire.Unlink, wire.Params{Inode: dirIno, Name: "hello"})
	call(t, tr, wire.Rmdir, wire.Params{Inode: 1, Name: "dir"})
	st := call(t, tr, wire.Statfs, wire.Params{Inode: 1})
	if st.Stat == nil || st.Stat.Bsize == 0 {
		t.Fatalf("statfs %+v", st.Stat)
	}
	call(t, tr, wire.Access, wire.Params{Inode: 1, Mask: unix.R_OK})
}

func TestRejects(t *testing.T) {
	tr, _ := newTree(t)
	cases := []struct {
		name string
		p    wire.Params
		want syscall.Errno
		is   error
	}{
		{"dotdot", wire.Params{Namespace: "demo", Inode: 1, Name: ".."}, syscall.EINVAL, nil},
		{"slash", wire.Params{Namespace: "demo", Inode: 1, Name: "a/b"}, syscall.EINVAL, nil},
		{"missing", wire.Params{Namespace: "demo", Inode: 1, Name: "nope"}, syscall.ENOENT, nil},
		{"badns", wire.Params{Namespace: "../x", Inode: 1, Name: "a"}, 0, wire.ErrParams},
		{"noname", wire.Params{Namespace: "demo", Inode: 1}, 0, wire.ErrParams},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := callErr(t, tr, wire.Lookup, tc.p)
			if tc.is != nil {
				if !errors.Is(err, tc.is) {
					t.Fatalf("%v", err)
				}
				return
			}
			if got := errnoOf(t, err); got != tc.want {
				t.Fatalf("%v", got)
			}
		})
	}
}

func TestBadNamespaceWritesNothing(t *testing.T) {
	tr, dir := newTree(t)
	err := callErr(t, tr, wire.Lookup, wire.Params{Namespace: "../x", Inode: 1, Name: "a"})
	if !errors.Is(err, wire.ErrParams) {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "demo" {
		t.Fatalf("namespace escaped: %v", ents)
	}
}

func TestRenameRules(t *testing.T) {
	tr, _ := newTree(t)
	call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "d", Mode: 0o755})
	call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "f", Mode: 0o644})
	call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "full", Mode: 0o755})
	full := call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "full"})
	call(t, tr, wire.Create, wire.Params{Inode: full.Attr.Ino, Name: "c", Mode: 0o644})
	err := callErr(t, tr, wire.Rmdir, wire.Params{Inode: 1, Name: "full"})
	if errnoOf(t, err) != syscall.ENOTEMPTY {
		t.Fatal(err)
	}
	err = callErr(t, tr, wire.Rename, wire.Params{Inode: 1, Name: "f", NewInode: 1, NewName: "d"})
	if errnoOf(t, err) != syscall.EISDIR {
		t.Fatal(err)
	}
	err = callErr(t, tr, wire.Rename, wire.Params{Inode: 1, Name: "d", NewInode: 1, NewName: "f"})
	if errnoOf(t, err) != syscall.ENOTDIR {
		t.Fatal(err)
	}
	call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "g", Mode: 0o644})
	err = callErr(t, tr, wire.Rename, wire.Params{
		Inode: 1, Name: "f", NewInode: 1, NewName: "g", Flags: wire.RenameNoReplace,
	})
	if errnoOf(t, err) != syscall.EEXIST {
		t.Fatal(err)
	}
	err = callErr(t, tr, wire.Rename, wire.Params{
		Inode: 1, Name: "f", NewInode: 1, NewName: "g", Flags: wire.RenameExchange,
	})
	if errnoOf(t, err) != syscall.EINVAL {
		t.Fatal(err)
	}
	call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "f"})
	f := call(t, tr, wire.Open, wire.Params{Inode: call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "f"}).Attr.Ino, Flags: syscall.O_RDONLY})
	call(t, tr, wire.Release, wire.Params{Fh: f.Fh})
	err = callErr(t, tr, wire.Read, wire.Params{Fh: f.Fh, Size: 1})
	if errnoOf(t, err) != syscall.EBADF {
		t.Fatal(err)
	}
}

func TestNamespacesDoNotShare(t *testing.T) {
	tr, dir := newTree(t)
	for _, ns := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(dir, ns), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a, err := tr.Call(context.Background(), wire.Create, wire.Params{Namespace: "a", Inode: 1, Name: "f", Mode: 0o644})
	if err != nil {
		t.Fatal(err)
	}
	b, err := tr.Call(context.Background(), wire.Create, wire.Params{Namespace: "b", Inode: 1, Name: "f", Mode: 0o644})
	if err != nil {
		t.Fatal(err)
	}
	if a.Attr.Ino != 2 || b.Attr.Ino != 2 {
		t.Fatalf("inos %d %d", a.Attr.Ino, b.Attr.Ino)
	}
	_, err = tr.Call(context.Background(), wire.Lookup, wire.Params{Namespace: "a", Inode: 1, Name: "onlyb"})
	if errnoOf(t, err) != syscall.ENOENT {
		t.Fatal(err)
	}
}

func TestPrepareCreatesRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	tr := New(root)
	t.Cleanup(func() { _ = tr.Close() })
	if err := tr.Prepare(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		t.Fatalf("root %v %v", info, err)
	}
}

func TestPrepareRejectsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := New(file).Prepare(); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("file root: %v", err)
	}
}

func TestCheckNamespace(t *testing.T) {
	tr, dir := newTree(t)
	if err := tr.CheckNamespace("demo"); err != nil {
		t.Fatal(err)
	}
	if err := tr.CheckNamespace("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "later"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := tr.CheckNamespace("later"); err != nil {
		t.Fatal(err)
	}
}

func TestCallChecksNamespaceEveryTime(t *testing.T) {
	tr, dir := newTree(t)
	if _, err := tr.Call(context.Background(), wire.Getattr, wire.Params{Namespace: "demo", Inode: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "demo")); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Call(context.Background(), wire.Getattr, wire.Params{Namespace: "demo", Inode: 1}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("call after delete: %v", err)
	}
}

func TestCallMissingNamespace(t *testing.T) {
	tr, _ := newTree(t)
	_, err := tr.Call(context.Background(), wire.Lookup, wire.Params{Namespace: "missing", Inode: 1})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("call: %v", err)
	}
}

func TestCheckNamespaceAfterDelete(t *testing.T) {
	tr, dir := newTree(t)
	if err := tr.CheckNamespace("demo"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "demo")); err != nil {
		t.Fatal(err)
	}
	if err := tr.CheckNamespace("demo"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted namespace: %v", err)
	}
}

func TestReleaseFailureDropsLocks(t *testing.T) {
	tr, _ := newTree(t)
	ino, fh := lockFile(t, tr, "a")
	call(t, tr, wire.Setlk, lp(ino, fh, "A", 1, wire.LockWrite, 100, 1))

	tr.fmu.Lock()
	f := tr.files[fh].f
	tr.fmu.Unlock()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := tr.Call(context.Background(), wire.Release, wire.Params{
		Namespace: "demo", Inode: ino, Fh: fh, Data: []byte("x"),
	})
	if err == nil {
		t.Fatal("release with a closed file succeeded")
	}
	call(t, tr, wire.Setlk, lp(ino, 0, "B", 2, wire.LockWrite, 100, 1))
}

// TestTreeLockRefusesSecondServerAndReleasesOnClose verifies that Lock refuses
// a second Tree on the same data directory and releases the flock on Close.
func TestTreeLockRefusesSecondServerAndReleasesOnClose(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	first := New(root)
	t.Cleanup(func() { _ = first.Close() })
	if err := first.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := first.Lock(); err != nil {
		t.Fatalf("first.Lock: %v", err)
	}

	second := New(root)
	t.Cleanup(func() { _ = second.Close() })
	if err := second.Prepare(); err != nil {
		t.Fatal(err)
	}
	err := second.Lock()
	if err == nil || !strings.Contains(err.Error(), "is already served by pid ") {
		t.Fatalf("second.Lock = %v, want already served by pid error", err)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("first.Close: %v", err)
	}
	if err := second.Lock(); err != nil {
		t.Fatalf("second.Lock after first.Close: %v", err)
	}
}

// TestTreeLockRejectsSymlinkAndProtectsLockFile verifies that Lock refuses a
// symlinked .fs-relay.lock without truncating the target and that namespace
// operations through a parent symlink cannot unlink .fs-relay.lock.
func TestTreeLockRejectsSymlinkAndProtectsLockFile(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "data")
	tr := New(root)
	t.Cleanup(func() { _ = tr.Close() })
	if err := tr.Prepare(); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(root, ".fs-relay.lock")
	if err := os.Symlink(victim, lockPath); err != nil {
		t.Fatal(err)
	}
	if err := tr.Lock(); err == nil {
		t.Fatal("Lock succeeded on a symlinked .fs-relay.lock")
	}
	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "keep" {
		t.Fatalf("victim = %q, %v; want keep", got, err)
	}
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := tr.Lock(); err != nil {
		t.Fatalf("tr.Lock: %v", err)
	}
	up := call(t, tr, wire.Symlink, wire.Params{Inode: 1, Name: "up", Target: ".."})
	err = callErr(t, tr, wire.Unlink, wire.Params{Inode: up.Attr.Ino, Name: ".fs-relay.lock"})
	if errnoOf(t, err) != syscall.EINVAL {
		t.Fatalf("unlink via .. symlink = %v, want EINVAL", err)
	}
	if err := os.Symlink(".", filepath.Join(root, "symns")); err != nil {
		t.Fatal(err)
	}
	_, err = tr.Call(context.Background(), wire.Unlink, wire.Params{Namespace: "symns", Inode: 1, Name: ".fs-relay.lock"})
	if errnoOf(t, err) != syscall.ENOTDIR {
		t.Fatalf("unlink via symlinked namespace = %v, want ENOTDIR", err)
	}
	second := New(root)
	t.Cleanup(func() { _ = second.Close() })
	if err := second.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := second.Lock(); err == nil {
		t.Fatal("second.Lock succeeded after attempted symlink unlink")
	}
}

func seedOpenReadOnlyFixture(t *testing.T) *Tree {
	t.Helper()
	tr, root := newTree(t)
	nsDir := filepath.Join(root, "demo")
	outside := filepath.Join(root, "secret.txt")
	sub := filepath.Join(nsDir, "sub")
	for _, fn := range []func() error{
		func() error { return os.WriteFile(outside, []byte("secret"), 0o600) },
		func() error { return os.Mkdir(sub, 0o755) },
		func() error { return os.WriteFile(filepath.Join(sub, "data.bin"), []byte("hello-parquet"), 0o644) },
		func() error { return os.Symlink("sub/data.bin", filepath.Join(nsDir, "inside-link")) },
		func() error { return os.Symlink("../secret.txt", filepath.Join(nsDir, "escape-rel")) },
		func() error { return os.Symlink(outside, filepath.Join(nsDir, "escape-abs")) },
		func() error { return syscall.Mkfifo(filepath.Join(nsDir, "pipe"), 0o600) },
	} {
		if err := fn(); err != nil {
			t.Fatal(err)
		}
	}
	return tr
}

func TestOpenReadOnlyValid(t *testing.T) {
	tr := seedOpenReadOnlyFixture(t)
	for _, tc := range []struct {
		name string
		rel  string
	}{
		{name: "nested regular file", rel: "sub/data.bin"},
		{name: "in-namespace relative symlink", rel: "inside-link"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, info, err := tr.OpenReadOnly("demo", tc.rel)
			if err != nil {
				t.Fatalf("OpenReadOnly(%q): %v", tc.rel, err)
			}
			defer f.Close()
			var buf [32]byte
			n, err := f.Read(buf[:])
			if err != nil || info.Size() != int64(len("hello-parquet")) || string(buf[:n]) != "hello-parquet" {
				t.Fatalf("size=%d data=%q err=%v", info.Size(), buf[:n], err)
			}
		})
	}
}

func TestOpenReadOnlyErrors(t *testing.T) {
	tr := seedOpenReadOnlyFixture(t)
	for _, tc := range []struct {
		name string
		ns   string
		rel  string
		want error
	}{
		{name: "missing namespace", ns: "nope", rel: "sub/data.bin", want: os.ErrNotExist},
		{name: "bad namespace", ns: "../demo", rel: "sub/data.bin", want: wire.ErrParams},
		{name: "empty path", ns: "demo", rel: "", want: syscall.EINVAL},
		{name: "dot path", ns: "demo", rel: ".", want: syscall.EINVAL},
		{name: "relative traversal", ns: "demo", rel: "../secret.txt", want: syscall.EINVAL},
		{name: "nested traversal", ns: "demo", rel: "sub/../../secret.txt", want: syscall.EINVAL},
		{name: "absolute path", ns: "demo", rel: "/etc/passwd", want: syscall.EINVAL},
		{name: "symlink escape relative", ns: "demo", rel: "escape-rel", want: syscall.EINVAL},
		{name: "symlink escape absolute", ns: "demo", rel: "escape-abs", want: syscall.EINVAL},
		{name: "directory target", ns: "demo", rel: "sub", want: syscall.EISDIR},
		{name: "fifo non-regular", ns: "demo", rel: "pipe", want: syscall.EINVAL},
		{name: "missing file", ns: "demo", rel: "missing.parquet", want: os.ErrNotExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, err := tr.OpenReadOnly(tc.ns, tc.rel)
			if f != nil {
				_ = f.Close()
				t.Fatalf("expected nil file for %q", tc.rel)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("OpenReadOnly(%q, %q) = %v, want %v", tc.ns, tc.rel, err, tc.want)
			}
		})
	}
}

func TestMapRootOpenErrPreservesServerErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{name: "EMFILE preserved", err: &os.PathError{Op: "openat", Path: "a", Err: syscall.EMFILE}, want: syscall.EMFILE},
		{name: "EIO preserved", err: &os.PathError{Op: "openat", Path: "a", Err: syscall.EIO}, want: syscall.EIO},
		{name: "EXDEV mapped", err: &os.PathError{Op: "openat", Path: "a", Err: syscall.EXDEV}, want: syscall.EINVAL},
		{name: "root escape mapped", err: &os.PathError{Op: "openat", Path: "a", Err: errors.New("path escapes from parent")}, want: syscall.EINVAL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mapRootOpenErr(tc.err)
			if !errors.Is(got, tc.want) {
				t.Fatalf("mapRootOpenErr(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func seedDirFiles(t *testing.T, dir string, count int) map[string]struct{} {
	t.Helper()
	want := make(map[string]struct{}, count)
	for i := range count {
		name := fmt.Sprintf("f-%05d", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		want[name] = struct{}{}
	}
	return want
}

func assertCursorCount(t *testing.T, tr *Tree, want int) {
	t.Helper()
	tr.cmu.Lock()
	n := len(tr.cursors)
	tr.cmu.Unlock()
	if n != want {
		t.Fatalf("open cursors = %d, want %d", n, want)
	}
}

func collectAllPages(t *testing.T, tr *Tree, ino uint64, client string) (map[string]struct{}, int) {
	t.Helper()
	got := map[string]struct{}{}
	cursor := ""
	pages := 0
	for {
		res := call(t, tr, wire.Readdir, wire.Params{Inode: ino, Cursor: cursor, Client: client})
		pages++
		for _, e := range res.Entries {
			if _, dup := got[e.Name]; dup {
				t.Fatalf("duplicate entry %q", e.Name)
			}
			got[e.Name] = struct{}{}
		}
		if res.Next == "" {
			return got, pages
		}
		cursor = res.Next
	}
}

func TestReaddirPagination(t *testing.T) {
	for _, tc := range []struct {
		name      string
		count     int
		pageMax   int
		pageBytes int
		wantPages int
	}{
		{name: "empty", count: 0, pageMax: 10, pageBytes: 64 << 10, wantPages: 1},
		{name: "single page", count: 5, pageMax: 10, pageBytes: 64 << 10, wantPages: 1},
		{name: "exact boundary", count: 10, pageMax: 10, pageBytes: 64 << 10, wantPages: 1},
		{name: "multi page count", count: 25, pageMax: 10, pageBytes: 64 << 10, wantPages: 3},
		{name: "multi page bytes", count: 10, pageMax: 100, pageBytes: 250, wantPages: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, root := newTree(t)
			tr.pageMax = tc.pageMax
			tr.pageBytes = tc.pageBytes
			want := seedDirFiles(t, filepath.Join(root, "demo"), tc.count)
			got, pages := collectAllPages(t, tr, 1, "c1")
			if pages != tc.wantPages || len(got) != len(want) {
				t.Fatalf("pages=%d (want %d), entries=%d (want %d)", pages, tc.wantPages, len(got), len(want))
			}
			assertCursorCount(t, tr, 0)
		})
	}
}

func TestReaddirCursorLifecycle(t *testing.T) {
	tr, root := newTree(t)
	tr.pageMax = 2
	tr.cursorCap = 2
	tr.cursorTTL = 10 * time.Second
	var nowSec atomic.Int64
	nowSec.Store(1000)
	tr.now = func() time.Time { return time.Unix(nowSec.Load(), 0) }
	if err := os.Mkdir(filepath.Join(root, "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	seedDirFiles(t, filepath.Join(root, "demo"), 6)
	sub := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "sub"})

	// Malformed and unknown cursors.
	if got := errnoOf(t, callErr(t, tr, wire.Readdir, wire.Params{Inode: 1, Cursor: "bad"})); got != syscall.EINVAL {
		t.Fatalf("malformed = %v, want EINVAL", got)
	}
	unknown := strings.Repeat("a", 32)
	if got := errnoOf(t, callErr(t, tr, wire.Readdir, wire.Params{Inode: 1, Cursor: unknown})); got != syscall.ESTALE {
		t.Fatalf("unknown = %v, want ESTALE", got)
	}

	// Isolation: wrong ns, wrong inode, wrong client return EINVAL without dropping the cursor.
	p1 := call(t, tr, wire.Readdir, wire.Params{Inode: 1, Client: "c1"})
	if p1.Next == "" {
		t.Fatal("expected cursor")
	}
	for _, p := range []wire.Params{
		{Namespace: "other", Inode: 1, Cursor: p1.Next, Client: "c1"},
		{Namespace: "demo", Inode: sub.Attr.Ino, Cursor: p1.Next, Client: "c1"},
		{Namespace: "demo", Inode: 1, Cursor: p1.Next, Client: "c2"},
	} {
		if got := errnoOf(t, callErr(t, tr, wire.Readdir, p)); got != syscall.EINVAL {
			t.Fatalf("mismatch %+v = %v, want EINVAL", p, got)
		}
	}
	// Early release drops the cursor cleanly.
	call(t, tr, wire.Releasedir, wire.Params{Inode: 1, Cursor: p1.Next, Client: "c1"})
	assertCursorCount(t, tr, 0)
	if got := errnoOf(t, callErr(t, tr, wire.Readdir, wire.Params{Inode: 1, Cursor: p1.Next, Client: "c1"})); got != syscall.ESTALE {
		t.Fatalf("after release = %v, want ESTALE", got)
	}

	// Cap eviction: 3rd cursor evicts the oldest.
	cA := call(t, tr, wire.Readdir, wire.Params{Inode: 1, Client: "c1"}).Next
	nowSec.Add(1)
	cB := call(t, tr, wire.Readdir, wire.Params{Inode: 1, Client: "c2"}).Next
	nowSec.Add(1)
	cC := call(t, tr, wire.Readdir, wire.Params{Inode: 1, Client: "c1"}).Next
	assertCursorCount(t, tr, 2)
	if got := errnoOf(t, callErr(t, tr, wire.Readdir, wire.Params{Inode: 1, Cursor: cA, Client: "c1"})); got != syscall.ESTALE {
		t.Fatalf("evicted = %v, want ESTALE", got)
	}

	// ReleaseClient drops c1's cursor but leaves c2's cursor intact.
	tr.ReleaseClient("demo", "c1")
	if got := errnoOf(t, callErr(t, tr, wire.Readdir, wire.Params{Inode: 1, Cursor: cC, Client: "c1"})); got != syscall.ESTALE {
		t.Fatalf("after ReleaseClient = %v, want ESTALE", got)
	}

	// TTL expiry drops c2's cursor.
	nowSec.Add(15)
	if got := errnoOf(t, callErr(t, tr, wire.Readdir, wire.Params{Inode: 1, Cursor: cB, Client: "c2"})); got != syscall.ESTALE {
		t.Fatalf("expired = %v, want ESTALE", got)
	}
}

func TestReaddirsBudgetSkipsOversized(t *testing.T) {
	tr, root := newTree(t)
	small := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "small"})
	big := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "big"})
	seedDirFiles(t, filepath.Join(root, "demo", "small"), 3)
	seedDirFiles(t, filepath.Join(root, "demo", "big"), wire.MaxReaddirsEntries+5)

	got := call(t, tr, wire.Readdirs, wire.Params{Inodes: []uint64{big.Attr.Ino, small.Attr.Ino}})
	if len(got.Listings) != 1 || got.Listings[0].Inode != small.Attr.Ino || len(got.Listings[0].Entries) != 3 {
		t.Fatalf("listings = %+v, want only small dir (3 entries)", got.Listings)
	}
}

func TestReadFitDirRejectsOverBudgetFirstEntry(t *testing.T) {
	tr, root := newTree(t)
	sub := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "tiny"})
	if err := os.WriteFile(filepath.Join(root, "demo", "tiny", strings.Repeat("x", 120)), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := readFitDir(tr, "demo", sub.Attr.Ino, 10, 64); ok {
		t.Fatal("readFitDir accepted a directory whose first entry exceeded maxBytes")
	}
}

func TestReadsPacksBeyondOld32Cap(t *testing.T) {
	tr, root := newTree(t)
	const count = 40
	inodes := make([]uint64, 0, count)
	for i := range count {
		name := fmt.Sprintf("tiny-%03d", i)
		if err := os.WriteFile(filepath.Join(root, "demo", name), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: name})
		inodes = append(inodes, res.Attr.Ino)
	}
	got := call(t, tr, wire.Reads, wire.Params{Inodes: inodes})
	if len(got.Blobs) != count {
		t.Fatalf("blobs = %d, want %d", len(got.Blobs), count)
	}
}

func TestReaddirRenameBetweenPages(t *testing.T) {
	for _, recreate := range []bool{false, true} {
		name := "rename"
		if recreate {
			name = "rename-and-recreate-old"
		}
		t.Run(name, func(t *testing.T) {
			tr, root := newTree(t)
			tr.pageMax = 2
			oldDir := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "old"})
			seedDirFiles(t, filepath.Join(root, "demo", "old"), 6)
			p1 := call(t, tr, wire.Readdir, wire.Params{Inode: oldDir.Attr.Ino, Client: "c1"})
			if p1.Next == "" {
				t.Fatal("expected multi-page cursor")
			}
			call(t, tr, wire.Rename, wire.Params{Inode: 1, Name: "old", NewInode: 1, NewName: "moved"})
			recreatedInos := map[uint64]bool{}
			if recreate {
				fresh := call(t, tr, wire.Mkdir, wire.Params{Inode: 1, Name: "old"})
				seedDirFiles(t, filepath.Join(root, "demo", "old"), 6)
				for _, e := range call(t, tr, wire.Readdir, wire.Params{Inode: fresh.Attr.Ino}).Entries {
					recreatedInos[e.Ino] = true
				}
			}
			verifyRenamedPages(t, tr, oldDir.Attr.Ino, p1.Next, recreatedInos)
		})
	}
}

func verifyRenamedPages(t *testing.T, tr *Tree, dirIno uint64, cursor string, forbidden map[uint64]bool) {
	t.Helper()
	for cursor != "" {
		res := call(t, tr, wire.Readdir, wire.Params{Inode: dirIno, Cursor: cursor, Client: "c1"})
		for _, e := range res.Entries {
			if forbidden[e.Ino] {
				t.Fatalf("child %q got inode %d from recreated old directory", e.Name, e.Ino)
			}
			look := call(t, tr, wire.Lookup, wire.Params{Inode: dirIno, Name: e.Name})
			if look.Attr.Ino != e.Ino {
				t.Fatalf("child %q inode %d != moved lookup inode %d", e.Name, e.Ino, look.Attr.Ino)
			}
		}
		cursor = res.Next
	}
}

func TestReaddirCursorScheduledExpiry(t *testing.T) {
	tr, root := newTree(t)
	tr.pageMax = 2
	tr.cursorTTL = 20 * time.Millisecond
	seedDirFiles(t, filepath.Join(root, "demo"), 6)
	p1 := call(t, tr, wire.Readdir, wire.Params{Inode: 1})
	if p1.Next == "" {
		t.Fatal("expected cursor")
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		tr.cmu.Lock()
		n := len(tr.cursors)
		tr.cmu.Unlock()
		if n == 0 {
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("abandoned cursor not reaped; %d still open", n)
		}
	}
}
