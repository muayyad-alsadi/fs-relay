package local

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"fs-relay/internal/wire"
)

// insensitive skips the test unless the temp volume finds other as name.
func insensitive(t *testing.T, dir, name, other string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "demo", name), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "demo", other)); err != nil {
		t.Skipf("volume tells %q from %q", name, other)
	}
}

func ino(t *testing.T, tr *Tree, name string) uint64 {
	t.Helper()
	return call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: name}).Attr.Ino
}

func TestDarwinOneInodeForEachSpelling(t *testing.T) {
	tests := []struct{ name, stored, other string }{
		{"case", "Foo", "foo"},
		{"NFC stored, NFD asked", "é", "é"},
		{"NFD stored, NFC asked", "ö", "ö"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, dir := newTree(t)
			insensitive(t, dir, tt.stored, tt.other)
			if a, b := ino(t, tr, tt.stored), ino(t, tr, tt.other); a != b {
				t.Fatalf("%q is %d, %q is %d", tt.stored, a, tt.other, b)
			}
		})
	}
}

func TestDarwinUnlinkOtherSpellingForgets(t *testing.T) {
	tr, dir := newTree(t)
	insensitive(t, dir, "Foo", "foo")
	old := ino(t, tr, "Foo")
	call(t, tr, wire.Unlink, wire.Params{Inode: 1, Name: "foo"})
	call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "Foo", Mode: 0o644, Flags: syscall.O_RDWR})
	if ino(t, tr, "Foo") == old {
		t.Fatal("a new file got the inode of the removed one")
	}
}

func TestDarwinCaseOnlyRename(t *testing.T) {
	tr, dir := newTree(t)
	insensitive(t, dir, "foo", "FOO")
	old := ino(t, tr, "foo")
	call(t, tr, wire.Rename, wire.Params{Inode: 1, Name: "foo", NewInode: 1, NewName: "FOO"})
	if got := ino(t, tr, "FOO"); got != old {
		t.Fatalf("after rename %d, want %d", got, old)
	}
	names, err := os.ReadDir(filepath.Join(dir, "demo"))
	if err != nil || len(names) != 1 || names[0].Name() != "FOO" {
		t.Fatalf("listing %v %v", names, err)
	}
}

func TestDarwinHardLinkKeepsItsName(t *testing.T) {
	tr, dir := newTree(t)
	ns := filepath.Join(dir, "demo")
	if err := os.WriteFile(filepath.Join(ns, "a"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(ns, "a"), filepath.Join(ns, "b")); err != nil {
		t.Fatal(err)
	}
	b := ino(t, tr, "b")
	call(t, tr, wire.Unlink, wire.Params{Inode: 1, Name: "b"})
	if _, err := tr.Call(context.Background(), wire.Getattr, wire.Params{Namespace: "demo", Inode: ino(t, tr, "a")}); err != nil {
		t.Fatalf("a after unlink of b: %v", err)
	}
	if ino(t, tr, "a") == b {
		t.Fatal("two links share one key")
	}
}

// create keys the name as the volume stores it: HFS+ stores a composed
// name decomposed, and a lookup of the stored name finds the same inode.
func TestDarwinCreateKeysStoredName(t *testing.T) {
	tr, dir := newTree(t)
	made := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "\xc3\xa9", Mode: 0o644, Flags: syscall.O_RDWR})
	names, err := os.ReadDir(filepath.Join(dir, "demo"))
	if err != nil || len(names) != 1 {
		t.Fatalf("listing %v %v", names, err)
	}
	if got := ino(t, tr, names[0].Name()); got != made.Attr.Ino {
		t.Fatalf("stored %q is %d, create gave %d", names[0].Name(), got, made.Attr.Ino)
	}
}

// resolve keys every name of a path as lookup does, parents included.
func TestDarwinResolveKeysEveryName(t *testing.T) {
	tr, dir := newTree(t)
	ns := filepath.Join(dir, "demo")
	if err := os.Mkdir(filepath.Join(ns, "Dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ns, "Dir", "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(ns, "dir")); err != nil {
		t.Skip("volume tells Dir from dir")
	}
	parent := ino(t, tr, "Dir")
	want := call(t, tr, wire.Lookup, wire.Params{Inode: parent, Name: "file"}).Attr.Ino
	res := call(t, tr, wire.Resolve, wire.Params{Paths: []string{"dir/file"}})
	if len(res.Inodes) != 1 || res.Inodes[0] != want {
		t.Fatalf("resolve %v, lookup %d", res.Inodes, want)
	}
}

// Renaming over an existing entry with another case drops the replaced
// entry's stored key and moves the source inode to the resulting name.
func TestDarwinRenameOverOtherCase(t *testing.T) {
	tr, dir := newTree(t)
	insensitive(t, dir, "Dst", "dst")
	if err := os.WriteFile(filepath.Join(dir, "demo", "src"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcIno := ino(t, tr, "src")
	dstIno := ino(t, tr, "Dst")
	call(t, tr, wire.Rename, wire.Params{Inode: 1, Name: "src", NewInode: 1, NewName: "dst"})
	if got := ino(t, tr, "dst"); got != srcIno {
		t.Fatalf("dst inode %d, want src %d", got, srcIno)
	}
	if _, err := tr.Call(context.Background(), wire.Getattr, wire.Params{Namespace: "demo", Inode: dstIno}); err == nil {
		t.Fatal("replaced destination inode still resolves")
	}
}
