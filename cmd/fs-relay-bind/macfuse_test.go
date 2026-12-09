package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hanwen/go-fuse/v2/fuse"
)

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, nil, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestFindMountHelper(t *testing.T) {
	cases := []struct {
		name   string
		create []string
		want   string // file name expected, empty means an error
	}{
		{"none present", nil, ""},
		{"second present", []string{"second"}, "second"},
		{"first present", []string{"first"}, "first"},
		{"both present, first wins", []string{"first", "second"}, "first"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range tc.create {
				touch(t, filepath.Join(dir, name))
			}
			paths := []string{filepath.Join(dir, "first"), filepath.Join(dir, "second")}
			got, err := findMountHelper(paths)
			if tc.want == "" {
				if err == nil || !strings.Contains(err.Error(), howtoURL) {
					t.Fatalf("want an error with the howto URL, got %v", err)
				}
				return
			}
			if err != nil || got != filepath.Join(dir, tc.want) {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestHowtoURL(t *testing.T) {
	const want = "https://github.com/muayyad-alsadi/fs-relay/blob/main/docs/howto-macos.md"
	if howtoURL != want {
		t.Fatalf("howtoURL = %q", howtoURL)
	}
}

func TestMacfuseHelpers(t *testing.T) {
	got := macfuseHelpers()
	want := []string{
		"/Library/Filesystems/macfuse.fs/Contents/Resources/mount_macfuse",
		"/Library/Filesystems/osxfuse.fs/Contents/Resources/mount_osxfuse",
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("helpers = %v", got)
	}
}

func TestLockWarning(t *testing.T) {
	cases := []struct {
		name    string
		offered uint64
		warns   bool
	}{
		{"both", fuse.CAP_POSIX_LOCKS | fuse.CAP_FLOCK_LOCKS, false},
		{"posix only", fuse.CAP_POSIX_LOCKS, false},
		{"flock only", fuse.CAP_FLOCK_LOCKS, false},
		{"neither", fuse.CAP_ASYNC_READ, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := lockWarning(tc.offered)
			if (w != "") != tc.warns {
				t.Fatalf("warning %q, want warn=%v", w, tc.warns)
			}
			if tc.warns && !strings.Contains(w, howtoURL) {
				t.Fatalf("warning lacks the howto URL: %q", w)
			}
		})
	}
}
