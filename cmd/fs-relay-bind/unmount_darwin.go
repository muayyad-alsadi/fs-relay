package main

import (
	"context"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

// unmountHint is the command the busy messages tell the user to run.
const unmountHint = "diskutil unmount force"

// lazyUnmount force-unmounts a busy macFUSE mountpoint.
func lazyUnmount(mnt string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "diskutil", "unmount", "force", mnt).Run(); err == nil {
		return nil
	}
	return unix.Unmount(mnt, unix.MNT_FORCE)
}
