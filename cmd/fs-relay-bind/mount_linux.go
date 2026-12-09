package main

import (
	"fmt"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// statfsTTL is 0 on Linux: every STATFS goes to the server.
const statfsTTL = 0

// platformOptions adds nothing on Linux.
func platformOptions(opts *fs.Options, ns string) {}

// preflight has nothing to check on Linux.
func preflight() error { return nil }

// mountError wraps a failed mount.
func mountError(err error) error { return fmt.Errorf("mount: %w", err) }

// afterMount has nothing to check on Linux.
func afterMount(srv *fuse.Server) {}
