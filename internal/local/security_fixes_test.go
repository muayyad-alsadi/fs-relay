package local

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

func TestSymlinkEscapeRefused(t *testing.T) {
	tr, root := newTree(t)
	outsideFile := filepath.Join(root, "outside.txt")
	outsideDir := filepath.Join(root, "outside-dir")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "hidden"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	fileLink := call(t, tr, wire.Symlink, wire.Params{Inode: 1, Name: "fileLink", Target: "../outside.txt"})
	dirLink := call(t, tr, wire.Symlink, wire.Params{Inode: 1, Name: "dirLink", Target: "../outside-dir"})

	cases := []struct {
		name   string
		method string
		params wire.Params
		want   []syscall.Errno
	}{
		{
			name:   "create over symlink",
			method: wire.Create,
			params: wire.Params{Inode: 1, Name: "fileLink", Flags: syscall.O_WRONLY, Mode: 0o644},
			want:   []syscall.Errno{syscall.ELOOP},
		},
		{
			name:   "open symlink",
			method: wire.Open,
			params: wire.Params{Inode: fileLink.Attr.Ino, Flags: syscall.O_RDONLY},
			want:   []syscall.Errno{syscall.ELOOP},
		},
		{
			name:   "read symlink without fh",
			method: wire.Read,
			params: wire.Params{Inode: fileLink.Attr.Ino, Size: 16},
			want:   []syscall.Errno{syscall.ELOOP},
		},
		{
			name:   "readdir dir symlink",
			method: wire.Readdir,
			params: wire.Params{Inode: dirLink.Attr.Ino},
			want:   []syscall.Errno{syscall.ELOOP, syscall.ENOTDIR},
		},
		{
			name:   "opendir dir symlink",
			method: wire.Opendir,
			params: wire.Params{Inode: dirLink.Attr.Ino},
			want:   []syscall.Errno{syscall.ENOTDIR, syscall.ELOOP},
		},
		{
			name:   "setattr chmod symlink",
			method: wire.Setattr,
			params: wire.Params{Inode: fileLink.Attr.Ino, Valid: wire.SetMode, Mode: 0o644},
			want:   []syscall.Errno{syscall.ELOOP},
		},
		{
			name:   "setattr truncate symlink",
			method: wire.Setattr,
			params: wire.Params{Inode: fileLink.Attr.Ino, Valid: wire.SetSize, Size: 0},
			want:   []syscall.Errno{syscall.ELOOP},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := callErr(t, tr, tc.method, tc.params)
			got := errnoOf(t, err)
			if !hasErrno(tc.want, got) {
				t.Fatalf("%s: errno = %v, want one of %v", tc.method, got, tc.want)
			}
		})
	}

	assertOutsideUnchanged(t, outsideFile)
	assertNormalSymlinkOps(t, tr, fileLink.Attr.Ino)
}

func hasErrno(want []syscall.Errno, got syscall.Errno) bool {
	for _, w := range want {
		if got == w {
			return true
		}
	}
	return false
}

func assertOutsideUnchanged(t *testing.T, outsideFile string) {
	t.Helper()
	gotData, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotData) != "secret" {
		t.Fatalf("outside file modified: %q", gotData)
	}
	info, err := os.Lstat(outsideFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("outside file mode changed: %o", info.Mode().Perm())
	}
}

func assertNormalSymlinkOps(t *testing.T, tr *Tree, linkIno uint64) {
	t.Helper()
	if got := call(t, tr, wire.Readlink, wire.Params{Inode: linkIno}).Target; got != "../outside.txt" {
		t.Fatalf("readlink = %q, want ../outside.txt", got)
	}
	call(t, tr, wire.Rename, wire.Params{Inode: 1, Name: "fileLink", NewInode: 1, NewName: "movedLink"})
	call(t, tr, wire.Unlink, wire.Params{Inode: 1, Name: "movedLink"})
}

func TestFailedLookupNoInodeLeak(t *testing.T) {
	tr, _ := newTree(t)
	countInodes := func() (int, int) {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if st := tr.ns["demo"]; st != nil {
			return len(st.byPath), len(st.byIno)
		}
		return 0, 0
	}
	initPath, initIno := countInodes()

	cases := []struct {
		name  string
		names []string
		want  syscall.Errno
	}{
		{
			name:  "single missing",
			names: []string{"does-not-exist"},
			want:  syscall.ENOENT,
		},
		{
			name:  "many missing",
			names: numberedNames("miss-", 50),
			want:  syscall.ENOENT,
		},
		{
			name:  "max allowed missing",
			names: []string{strings.Repeat("x", 255)},
			want:  syscall.ENOENT,
		},
		{
			name:  "256 byte name",
			names: []string{strings.Repeat("a", 256)},
			want:  syscall.ENAMETOOLONG,
		},
		{
			name:  "1024 byte name",
			names: []string{strings.Repeat("b", 1024)},
			want:  syscall.ENAMETOOLONG,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, name := range tc.names {
				err := callErr(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: name})
				if got := errnoOf(t, err); got != tc.want {
					t.Fatalf("lookup(%d bytes): errno = %v, want %v", len(name), got, tc.want)
				}
			}
		})
	}

	gotPath, gotIno := countInodes()
	if gotPath != initPath || gotIno != initIno {
		t.Fatalf("inode map grew: byPath %d->%d, byIno %d->%d", initPath, gotPath, initIno, gotIno)
	}
}

func numberedNames(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", prefix, i)
	}
	return out
}

func TestFIFOOpenDoesNotBlock(t *testing.T) {
	tr, root := newTree(t)
	fifoPath := filepath.Join(root, "demo", "pipe")
	if err := unix.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatal(err)
	}
	fifoIno := call(t, tr, wire.Lookup, wire.Params{Inode: 1, Name: "pipe"}).Attr.Ino

	cases := []struct {
		name   string
		method string
		params wire.Params
		want   []syscall.Errno
	}{
		{
			name:   "open read-only",
			method: wire.Open,
			params: wire.Params{Inode: fifoIno, Flags: syscall.O_RDONLY},
			want:   []syscall.Errno{syscall.EINVAL},
		},
		{
			name:   "open write-only",
			method: wire.Open,
			params: wire.Params{Inode: fifoIno, Flags: syscall.O_WRONLY},
			want:   []syscall.Errno{syscall.ENXIO, syscall.EINVAL},
		},
		{
			name:   "open read-write",
			method: wire.Open,
			params: wire.Params{Inode: fifoIno, Flags: syscall.O_RDWR},
			want:   []syscall.Errno{syscall.EINVAL},
		},
		{
			name:   "create over fifo",
			method: wire.Create,
			params: wire.Params{Inode: 1, Name: "pipe", Flags: syscall.O_RDONLY, Mode: 0o644},
			want:   []syscall.Errno{syscall.EINVAL},
		},
		{
			name:   "read without fh",
			method: wire.Read,
			params: wire.Params{Inode: fifoIno, Size: 16},
			want:   []syscall.Errno{syscall.EINVAL},
		},
		{
			name:   "setattr truncate fifo",
			method: wire.Setattr,
			params: wire.Params{Inode: fifoIno, Valid: wire.SetSize, Size: 0},
			want:   []syscall.Errno{syscall.ENXIO, syscall.EINVAL},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := callErr(t, tr, tc.method, tc.params)
			got := errnoOf(t, err)
			if !hasErrno(tc.want, got) {
				t.Fatalf("%s: errno = %v, want one of %v", tc.method, got, tc.want)
			}
		})
	}

	res := call(t, tr, wire.Reads, wire.Params{Inodes: []uint64{fifoIno}})
	if len(res.Blobs) != 0 {
		t.Fatalf("reads on fifo returned %d blobs, want 0", len(res.Blobs))
	}
}
