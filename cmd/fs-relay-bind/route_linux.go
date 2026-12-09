package main

import (
	"context"
	"syscall"

	"fs-relay/internal/wire"

	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/hanwen/go-fuse/v2/splice"
)

func spliceCeiling() int {
	if !splice.Resizable() {
		return 0
	}
	n := splice.MaxPipeSize() - wire.RawSpare
	if n < 0 {
		return 0
	}
	return n
}

func (h *handle) readPipe(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno, bool) {
	pair, err := splice.Get()
	if err != nil {
		return nil, 0, false
	}
	if err := pair.Grow(len(dest) + wire.RawSpare); err != nil {
		splice.Done(pair)
		return nil, 0, false
	}
	m, err := h.n.r.ReadToPipe(ctx, h.ino, h.fh, off, len(dest), int(pair.WriteFd()))
	if err != nil {
		splice.Drop(pair)
		if isTransport(err) {
			return nil, 0, false
		}
		return nil, toErrno(err), true
	}
	if m == 0 {
		splice.Done(pair)
		return fuse.ReadResultData(nil), 0, true
	}
	return fuse.ReadResultPipe(pair, m), 0, true
}
