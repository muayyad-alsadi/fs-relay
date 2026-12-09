package main

import (
	"syscall"
	"testing"

	"fs-relay/internal/wire"
)

func TestToErrnoUnknownLinuxNumberIsEIO(t *testing.T) {
	for _, code := range []uint32{9999, 41, 133} {
		if got := toErrno(&wire.Error{Code: code}); got != syscall.EIO {
			t.Fatalf("code %d = %v, want EIO", code, got)
		}
	}
}
