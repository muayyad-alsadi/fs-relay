package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"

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
	if err := spliceMove(ctx, fd, pipeW, n, fd, unix.POLLIN); err != nil {
		return 0, err
	}
	return n, nil
}

func spliceMove(ctx context.Context, rfd, wfd, n, waitFd int, waitEvents int16) error {
	got := 0
	stall := 0
	for got < n {
		if err := ctx.Err(); err != nil {
			return err
		}
		c, err := unix.Splice(rfd, nil, wfd, nil, n-got, unix.SPLICE_F_MOVE|unix.SPLICE_F_NONBLOCK)
		if c > 0 {
			got += int(c)
			stall = 0
		}
		if got >= n {
			return nil
		}
		if err == nil {
			if c == 0 {
				return io.ErrUnexpectedEOF
			}
			continue
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		ready, err := waitSocket(ctx, waitFd, waitEvents)
		if err != nil {
			return err
		}
		if !ready {
			stall = 0
			continue
		}
		stall++
		if stall > 8 {
			return fmt.Errorf("splice: stalled")
		}
	}
	return nil
}
