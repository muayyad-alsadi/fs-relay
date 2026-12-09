package main

import (
	"fmt"
	"log"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// statfsTTL is how long a STATFS answer is reused. macOS sends STATFS continuously.
const statfsTTL = time.Second

// platformOptions hides AppleDouble files from the server and names the volume.
func platformOptions(opts *fs.Options, ns string) {
	opts.MountOptions.Options = append(opts.MountOptions.Options, "noappledouble", "volname="+ns)
}

// preflight fails before any dial when macFUSE is not installed.
func preflight() error {
	_, err := findMountHelper(macfuseHelpers())
	return err
}

// mountError points a failed mount at the howto. The usual cause is an unapproved kernel extension.
func mountError(err error) error {
	return fmt.Errorf("mount: %w (macFUSE may need its kernel extension approved: %s)", err, howtoURL)
}

// afterMount warns once when the kernel did not offer remote locks.
func afterMount(srv *fuse.Server) {
	if w := lockWarning(srv.KernelSettings().Flags64()); w != "" {
		log.Print(w)
	}
}
