package client

import (
	"context"
	"net"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

// ReadToPipe splices a read reply into the write end of a pipe.
func (r *Raw) ReadToPipe(ctx context.Context, ino, fh uint64, off int64, n, pipeW int) (int, error) {
	return r.exchange(ctx, wire.RawRead, ino, fh, off, n, nil, pipeW)
}

func spliceToPipe(ctx context.Context, c *net.TCPConn, pipeW, n int) (int, error) {
	fd, err := dupFD(c)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)
	if err := wire.SpliceMove(ctx, fd, pipeW, n, fd, unix.POLLIN); err != nil {
		return 0, err
	}
	return n, nil
}
