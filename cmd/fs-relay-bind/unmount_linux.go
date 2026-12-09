package main

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// unmountHint is the command the busy messages tell the user to run.
const unmountHint = "fusermount3 -uz"

// lazyUnmount detaches a busy FUSE mountpoint so it clears when open files close.
func lazyUnmount(mnt string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "fusermount3", "-uz", mnt).Run(); err == nil {
		return nil
	}
	return syscall.Unmount(mnt, syscall.MNT_DETACH)
}
