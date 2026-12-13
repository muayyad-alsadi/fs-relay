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

func rawRead(tree *local.Tree, ns string, rc syscall.RawConn, pipe *rawBuf, req wire.RawRequest) error {
	n, err := tree.SpliceRead(context.Background(), ns, req.Inode, req.Fh, req.Offset, int(req.Length), pipe)
	if err != nil {
		_ = pipe.Reset()
		return rawStatus(rc, err)
	}
	if err := rawReply(rc, 0, n, n > 0); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	return spliceOut(rc, pipe.ReadFd(), n)
}

func rawWrite(h *hub, tree *local.Tree, ns string, rc syscall.RawConn, pipe *rawBuf, req wire.RawRequest) error {
	if err := spliceIn(rc, pipe.WriteFd(), int(req.Length)); err != nil {
		return err
	}
	n, err := tree.SpliceWrite(context.Background(), ns, req.Fh, req.Offset, pipe, int(req.Length))
	publishCall(h, tree, ns, wire.Write, wire.Params{Namespace: ns, Fh: req.Fh}, err)
	if err != nil {
		_ = pipe.Reset()
		return rawStatus(rc, err)
	}
	return rawReply(rc, 0, n, false)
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
