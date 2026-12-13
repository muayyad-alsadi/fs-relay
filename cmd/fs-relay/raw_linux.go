package main

import (
	"context"
	"net"
	"syscall"

	"fs-relay/internal/local"
	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

// rawBuf is the transfer state of one raw connection: on Linux, a pipe
// for splice.
type rawBuf = local.Pipe

// msgMore asks the kernel to hold a reply header until its data follows.
const msgMore = unix.MSG_MORE

func newRawBuf(_ net.Conn, max int) (*rawBuf, error) {
	return local.NewPipe(max + wire.RawSpare)
}

// rawBufCap returns the largest transfer the buffer can take.
func rawBufCap(want int) int {
	return local.PipeCapacity(want)
}

func (s *rawSession) read(req wire.RawRequest) error {
	n, err := s.tree.SpliceRead(context.Background(), s.ns, req.Inode, req.Fh, req.Offset, int(req.Length), s.buf)
	if err != nil {
		_ = s.buf.Reset()
		return rawStatus(s.rc, err)
	}
	if err := rawReply(s.rc, 0, n, n > 0); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	return spliceOut(s.rc, s.buf.ReadFd(), n)
}

func (s *rawSession) write(req wire.RawRequest) error {
	if err := spliceIn(s.rc, s.buf.WriteFd(), int(req.Length)); err != nil {
		return err
	}
	n, err := s.tree.SpliceWrite(context.Background(), s.ns, req.Fh, req.Offset, s.buf, int(req.Length))
	publishCall(s.h, s.tree, s.ns, wire.Write, wire.Params{Namespace: s.ns, Fh: req.Fh}, err)
	if err != nil {
		_ = s.buf.Reset()
		return rawStatus(s.rc, err)
	}
	return rawReply(s.rc, 0, n, false)
}

func spliceIn(rc syscall.RawConn, wfd, n int) error {
	fd, err := dupRaw(rc)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return local.SpliceMove(context.Background(), fd, wfd, n, fd, unix.POLLIN)
}

func spliceOut(rc syscall.RawConn, rfd, n int) error {
	fd, err := dupRaw(rc)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return local.SpliceMove(context.Background(), rfd, fd, n, fd, unix.POLLOUT)
}

func dupRaw(rc syscall.RawConn) (int, error) {
	var fd int
	var opErr error
	err := rc.Control(func(s uintptr) {
		fd, opErr = unix.Dup(int(s))
	})
	if err != nil {
		return -1, err
	}
	return fd, opErr
}
