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
