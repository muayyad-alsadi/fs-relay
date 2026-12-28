//go:build linux

package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	spliceStallLimit  = 8
	spliceFallbackBuf = 32 << 10
)

// SpliceMove moves exactly n bytes from rfd to wfd using splice.
// waitFd is the socket, and waitEvents is POLLIN or POLLOUT.
// poll(2) is level-triggered, so bytes already queued are not missed.
// When splice stalls on small segments, it falls back to read and write.
func SpliceMove(ctx context.Context, rfd, wfd, n, waitFd int, waitEvents int16) error {
	got, stall := 0, 0
	for got < n {
		if err := ctx.Err(); err != nil {
			return err
		}
		moved, retry, err := spliceStep(rfd, wfd, n-got)
		if moved > 0 {
			got += moved
			stall = 0
		}
		if got >= n || err != nil {
			return err
		}
		if retry {
			continue
		}
		next, fallback, err := waitSplice(ctx, waitFd, waitEvents, stall)
		if err != nil {
			return err
		}
		if fallback {
			return copyFallback(ctx, rfd, wfd, n-got)
		}
		stall = next
	}
	return nil
}

func waitSplice(ctx context.Context, waitFd int, waitEvents int16, stall int) (int, bool, error) {
	ready, err := waitSocket(ctx, waitFd, waitEvents)
	if err != nil {
		return 0, false, err
	}
	if !ready {
		return 0, false, nil
	}
	stall++
	return stall, stall > spliceStallLimit, nil
}

func spliceStep(rfd, wfd, rem int) (moved int, retry bool, err error) {
	c, err := unix.Splice(rfd, nil, wfd, nil, rem, unix.SPLICE_F_MOVE|unix.SPLICE_F_NONBLOCK)
	if err == nil {
		if c == 0 {
			return 0, false, io.ErrUnexpectedEOF
		}
		return int(c), true, nil
	}
	if errors.Is(err, syscall.EINTR) {
		return int(c), true, nil
	}
	if isAgain(err) {
		return int(c), false, nil
	}
	return int(c), false, err
}

func copyFallback(ctx context.Context, rfd, wfd, rem int) error {
	restore, err := ensureNonblock(wfd)
	if err != nil {
		return err
	}
	defer restore()
	size := min(rem, spliceFallbackBuf)
	buf := make([]byte, size)
	for rem > 0 {
		c, err := readChunk(ctx, rfd, buf[:min(len(buf), rem)])
		if err != nil {
			return err
		}
		if err := writeChunk(ctx, wfd, buf[:c]); err != nil {
			return err
		}
		rem -= c
	}
	return nil
}

func readChunk(ctx context.Context, rfd int, buf []byte) (int, error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		c, err := unix.Read(rfd, buf)
		if c > 0 {
			return c, nil
		}
		if c == 0 && err == nil {
			return 0, io.ErrUnexpectedEOF
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !isAgain(err) {
			return 0, err
		}
		if _, err := waitSocket(ctx, rfd, unix.POLLIN); err != nil {
			return 0, err
		}
	}
}

func ensureNonblock(fd int) (func(), error) {
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return nil, err
	}
	if flags&unix.O_NONBLOCK != 0 {
		return func() {}, nil
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags|unix.O_NONBLOCK); err != nil {
		return nil, err
	}
	return func() { _, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags) }, nil
}

func writeChunk(ctx context.Context, wfd int, data []byte) error {
	stall := 0
	for len(data) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		ready, err := waitSocket(ctx, wfd, unix.POLLOUT)
		if err != nil {
			return err
		}
		if !ready {
			stall++
			if stall > spliceStallLimit {
				return fmt.Errorf("splice: stalled")
			}
			continue
		}
		stall = 0
		c, err := unix.Write(wfd, data)
		if c > 0 {
			data = data[c:]
		}
		if err == nil || errors.Is(err, syscall.EINTR) || isAgain(err) {
			continue
		}
		return err
	}
	return nil
}

func waitSocket(ctx context.Context, fd int, ev int16) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	p := []unix.PollFd{{Fd: int32(fd), Events: ev | unix.POLLERR | unix.POLLHUP}}
	_, err := unix.Poll(p, 100)
	if errors.Is(err, syscall.EINTR) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	re := p[0].Revents
	if re&(unix.POLLIN|unix.POLLOUT) != 0 {
		return true, nil
	}
	if re&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
		return false, io.ErrUnexpectedEOF
	}
	return false, nil
}

func isAgain(err error) bool {
	return errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK)
}
