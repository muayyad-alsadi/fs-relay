package local

import (
	"context"
	"errors"
	"io"
	"syscall"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

// copyChunk bounds the buffer of one copy. macOS has no copy_file_range.
const copyChunk = 1 << 20

// copyLoop copies up to n bytes from rfd at offIn to wfd at offOut with
// pread and pwrite. A short count is EOF.
func copyLoop(rfd int, offIn int64, wfd int, offOut int64, n int) (int, error) {
	same, err := sameFile(rfd, wfd)
	if err != nil {
		return 0, err
	}
	if same && offIn < offOut+int64(n) && offOut < offIn+int64(n) {
		return 0, syscall.EINVAL // as copy_file_range on Linux
	}
	buf := make([]byte, min(n, copyChunk))
	copied := 0
	for copied < n {
		c, err := unix.Pread(rfd, buf[:min(len(buf), n-copied)], offIn+int64(copied))
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil || c == 0 {
			return copied, err
		}
		if err := pwriteAll(wfd, buf[:c], offOut+int64(copied)); err != nil {
			return copied, err
		}
		copied += c
	}
	return copied, nil
}

// sameFile reports whether two descriptors name one file.
func sameFile(a, b int) (bool, error) {
	var sa, sb unix.Stat_t
	if err := unix.Fstat(a, &sa); err != nil {
		return false, err
	}
	if err := unix.Fstat(b, &sb); err != nil {
		return false, err
	}
	return sa.Dev == sb.Dev && sa.Ino == sb.Ino, nil
}

func pwriteAll(fd int, b []byte, off int64) error {
	for len(b) > 0 {
		c, err := unix.Pwrite(fd, b, off)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		b = b[c:]
		off += int64(c)
	}
	return nil
}

// ReadAt reads up to len(buf) bytes of the named file at off, for the raw
// connection. A short count is EOF. macOS has no splice.
func (t *Tree) ReadAt(ctx context.Context, ns string, ino, fh uint64, off int64, buf []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f, done, err := t.source(ns, ino, fh)
	if err != nil {
		return 0, wrap("read", err)
	}
	defer done()
	n, err := f.ReadAt(buf, off)
	if errors.Is(err, io.EOF) {
		return n, nil
	}
	return n, err
}

// WriteAt writes buf into fh at off, for the raw connection.
func (t *Tree) WriteAt(ctx context.Context, ns string, fh uint64, off int64, buf []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return writeAt(t, wire.Params{Fh: fh, Offset: off, Data: buf}, "write")
}
