package local

import (
	"context"
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func copyLoop(rfd int, offIn int64, wfd int, offOut int64, n int) (int, error) {
	copied := 0
	for copied < n {
		roff := offIn + int64(copied)
		woff := offOut + int64(copied)
		c, err := unix.CopyFileRange(rfd, &roff, wfd, &woff, n-copied, 0)
		copied += c
		if err == nil {
			if c == 0 {
				return copied, nil
			}
			continue
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		return copied, err
	}
	return copied, nil
}

// SpliceRead moves up to n bytes from the named file into pipe. A short count is EOF.
func (t *Tree) SpliceRead(ctx context.Context, ns string, ino, fh uint64, off int64, n int, pipe *Pipe) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f, done, err := t.source(ns, ino, fh)
	if err != nil {
		return 0, wrap("read", err)
	}
	defer done()
	return spliceFile(f, &off, pipe.WriteFd(), n)
}

// SpliceWrite moves n bytes from pipe into fh at off. A filesystem that refuses splice is copied.
func (t *Tree) SpliceWrite(ctx context.Context, ns string, fh uint64, off int64, pipe *Pipe, n int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	h, err := t.use(fh)
	if err != nil {
		return 0, wrap("write", err)
	}
	defer t.done(h)
	moved, err := spliceInto(pipe.ReadFd(), h.f, &off, n)
	if err == nil || moved > 0 || !errors.Is(err, syscall.EINVAL) {
		return moved, err
	}
	return copyFromPipe(pipe, h.f, off, n)
}

func spliceFile(f *os.File, off *int64, wfd, n int) (int, error) {
	sc, err := f.SyscallConn()
	if err != nil {
		return 0, err
	}
	var moved int
	var opErr error
	ctrlErr := sc.Control(func(fd uintptr) {
		moved, opErr = spliceExact(int(fd), off, wfd, nil, n, unix.SPLICE_F_MOVE)
	})
	if ctrlErr != nil {
		return moved, ctrlErr
	}
	return moved, opErr
}

func spliceInto(rfd int, f *os.File, off *int64, n int) (int, error) {
	sc, err := f.SyscallConn()
	if err != nil {
		return 0, err
	}
	var moved int
	var opErr error
	ctrlErr := sc.Control(func(fd uintptr) {
		moved, opErr = spliceExact(rfd, nil, int(fd), off, n, unix.SPLICE_F_MOVE)
	})
	if ctrlErr != nil {
		return moved, ctrlErr
	}
	return moved, opErr
}

func spliceExact(rfd int, roff *int64, wfd int, woff *int64, n, flags int) (int, error) {
	got := 0
	for got < n {
		c, err := unix.Splice(rfd, roff, wfd, woff, n-got, flags)
		if c > 0 {
			got += int(c)
		}
		if err == nil {
			if c == 0 {
				return got, nil
			}
			continue
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		return got, err
	}
	return got, nil
}

func copyFromPipe(pipe *Pipe, f *os.File, off int64, n int) (int, error) {
	buf := make([]byte, n)
	got := 0
	for got < n {
		c, err := unix.Read(pipe.ReadFd(), buf[got:])
		if c > 0 {
			got += c
		}
		if err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return got, err
		}
		if c == 0 {
			break
		}
	}
	if _, err := f.WriteAt(buf[:got], off); err != nil {
		return 0, err
	}
	return got, nil
}
