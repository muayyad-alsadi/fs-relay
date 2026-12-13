package main

import (
	"context"
	"errors"
	"syscall"

	"fs-relay/internal/wire"
)

// toErrno turns a call error into this kernel's errno. The wire carries Linux
// numbers; wire.ErrnoFromWire converts them to the numbers of the running system.
func toErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return syscall.EINTR
	}
	var w *wire.Error
	if errors.As(err, &w) {
		if w.Code == 0 {
			return syscall.EIO
		}
		return wire.ErrnoFromWire(w.Code)
	}
	return syscall.EIO
}
