package main

import (
	"context"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fuse"
)

// spliceCeiling is 0 on Darwin: there is no splice(2), so route never picks viaRawPipe.
func spliceCeiling() int { return 0 }

// readPipe is not reached on Darwin; route never returns viaRawPipe.
func (h *handle) readPipe(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno, bool) {
	return nil, 0, false
}
