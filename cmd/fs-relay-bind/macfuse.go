package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/hanwen/go-fuse/v2/fuse"
)

// howtoURL is the macOS guide every macFUSE message points to.
const howtoURL = "https://github.com/" + bindUpdateRepo + "/blob/main/docs/howto-macos.md"

// macfuseHelpers lists, in order, the two absolute paths go-fuse looks at for the macFUSE mount helper.
func macfuseHelpers() []string {
	return []string{
		"/Library/Filesystems/macfuse.fs/Contents/Resources/mount_macfuse",
		"/Library/Filesystems/osxfuse.fs/Contents/Resources/mount_osxfuse",
	}
}

// findMountHelper returns the first path that exists, or an error that points to the howto.
func findMountHelper(paths []string) (string, error) {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errors.New("macFUSE is not installed; install it and approve its kernel extension: " + howtoURL)
}

// lockWarning is the one-time message for a mount whose kernel offered no lock capability.
// It is empty when POSIX or flock locks were offered. offered is the kernel INIT flag set.
func lockWarning(offered uint64) string {
	if offered&(fuse.CAP_POSIX_LOCKS|fuse.CAP_FLOCK_LOCKS) != 0 {
		return ""
	}
	return fmt.Sprintf("fs-relay-bind: locks on this mount are local to this Mac; update macFUSE to 5.5.0 or newer: %s", howtoURL)
}
