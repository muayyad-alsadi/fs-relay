package main

import (
	"context"
	"io"
	"net"
	"syscall"

	"fs-relay/internal/local"
	"fs-relay/internal/wire"
)

// rawBuf is the transfer state of one raw connection: on macOS, which has
// no splice, one buffer with room for a reply header in front of the data,
// and the connection that write data is read from.
type rawBuf struct {
	conn net.Conn
	b    []byte
}

// msgMore is 0: macOS has no MSG_MORE. A read reply goes out as one send.
const msgMore = 0

func newRawBuf(conn net.Conn, max int) (*rawBuf, error) {
	return &rawBuf{conn: conn, b: make([]byte, wire.RawRepLen+max)}, nil
}

// rawBufCap returns the largest transfer the buffer can take.
func rawBufCap(want int) int {
	return want
}

// Reset is a no-op: the buffer holds no bytes between requests.
func (*rawBuf) Reset() error { return nil }

// Close is a no-op: the buffer is memory.
func (*rawBuf) Close() error { return nil }

// rawRead reads into the buffer behind the reply header, then sends the
// header and the data in one send.
func rawRead(tree *local.Tree, ns string, rc syscall.RawConn, buf *rawBuf, req wire.RawRequest) error {
	data := buf.b[wire.RawRepLen : wire.RawRepLen+int(req.Length)]
	n, err := tree.ReadAt(context.Background(), ns, req.Inode, req.Fh, req.Offset, data)
	if err != nil {
		return rawStatus(rc, err)
	}
	if err := wire.PutRawReply(buf.b[:wire.RawRepLen], wire.RawReply{Length: uint32(n)}); err != nil {
		return err
	}
	return sendAll(rc, buf.b[:wire.RawRepLen+n], 0)
}

// rawWrite reads the data from the socket into the buffer, then writes it
// to the file.
func rawWrite(h *hub, tree *local.Tree, ns string, rc syscall.RawConn, buf *rawBuf, req wire.RawRequest) error {
	data := buf.b[:req.Length]
	if _, err := io.ReadFull(buf.conn, data); err != nil {
		return err
	}
	n, err := tree.WriteAt(context.Background(), ns, req.Fh, req.Offset, data)
	publishCall(h, tree, ns, wire.Write, wire.Params{Namespace: ns, Fh: req.Fh}, err)
	if err != nil {
		return rawStatus(rc, err)
	}
	return rawReply(rc, 0, n, false)
}
