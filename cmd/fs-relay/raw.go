package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"

	"fs-relay/internal/local"
	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

type rawSet struct {
	mu     sync.Mutex
	live   map[io.Closer]struct{}
	closed bool
}

func newRawSet() *rawSet {
	return &rawSet{live: map[io.Closer]struct{}{}}
}

// add closes c at once when the server is already stopping.
func (s *rawSet) add(c io.Closer) {
	s.mu.Lock()
	closed := s.closed
	if !closed {
		s.live[c] = struct{}{}
	}
	s.mu.Unlock()
	if closed {
		c.Close()
	}
}

func (s *rawSet) remove(c io.Closer) {
	s.mu.Lock()
	delete(s.live, c)
	s.mu.Unlock()
}

func (s *rawSet) closeAll() {
	s.mu.Lock()
	all := s.live
	s.live = map[io.Closer]struct{}{}
	s.closed = true
	s.mu.Unlock()
	for c := range all {
		c.Close()
	}
}

func rawLimits(tree *local.Tree) (int, int) {
	blk, err := tree.BlockSize()
	if err != nil || blk <= 0 {
		blk = 4096
	}
	return wire.RawLimits(blk, rawBufCap(wire.MaxWrite))
}

func serveRaw(h *hub, tree *local.Tree, set *rawSet, min, max int, w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	if err := wire.CheckNS(ns); err != nil {
		http.Error(w, "bad namespace", http.StatusBadRequest)
		return
	}
	if err := tree.CheckNamespace(ns); err != nil {
		writeNamespaceErr(w, ns, err)
		return
	}
	if r.Header.Get("Upgrade") != wire.RawProtocol {
		http.Error(w, "upgrade", http.StatusBadRequest)
		return
	}
	conn, rc, ok := hijackRaw(w, min, max)
	if !ok {
		return
	}
	defer conn.Close()
	pipe, err := newRawBuf(conn, max)
	if err != nil {
		return
	}
	defer pipe.Close()
	set.add(conn)
	defer set.remove(conn)
	s := rawSession{h: h, tree: tree, ns: ns, conn: conn, rc: rc, buf: pipe, max: max}
	s.loop()
}

func hijackRaw(w http.ResponseWriter, min, max int) (net.Conn, syscall.RawConn, bool) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return nil, nil, false
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return nil, nil, false
	}
	if brw.Reader.Buffered() != 0 {
		conn.Close()
		return nil, nil, false
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, nil, false
	}
	sc, ok := conn.(syscall.Conn)
	if !ok {
		fmt.Fprintf(conn, "HTTP/1.1 501 Not Implemented\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		conn.Close()
		return nil, nil, false
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		conn.Close()
		return nil, nil, false
	}
	_, err = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\nFsr-Raw-Min: %d\r\nFsr-Raw-Max: %d\r\n\r\n", wire.RawProtocol, min, max)
	if err != nil {
		conn.Close()
		return nil, nil, false
	}
	return conn, rc, true
}

type rawSession struct {
	h    *hub
	tree *local.Tree
	ns   string
	conn net.Conn
	rc   syscall.RawConn
	buf  *rawBuf
	max  int
}

func (s *rawSession) loop() {
	hdr := make([]byte, wire.RawReqLen)
	for {
		if _, err := io.ReadFull(s.conn, hdr); err != nil {
			return
		}
		req, err := wire.ParseRawRequest(hdr)
		if err != nil || int(req.Length) > s.max {
			return
		}
		if s.one(req) != nil {
			return
		}
	}
}

func (s *rawSession) one(req wire.RawRequest) error {
	switch req.Op {
	case wire.RawRead:
		return s.read(req)
	case wire.RawWrite:
		return s.write(req)
	default:
		return wire.ErrParams
	}
}

func rawStatus(rc syscall.RawConn, err error) error {
	return rawReply(rc, errnoCode(err), 0, false)
}

func errnoCode(err error) syscall.Errno {
	var n syscall.Errno
	if errors.As(err, &n) && n != 0 {
		return n
	}
	return syscall.EIO
}

func rawReply(rc syscall.RawConn, errno syscall.Errno, n int, more bool) error {
	var buf [wire.RawRepLen]byte
	if err := wire.PutRawReply(buf[:], wire.RawReply{Errno: wire.ErrnoToWire(errno), Length: uint32(n)}); err != nil {
		return err
	}
	flags := 0
	if more {
		flags = msgMore
	}
	return sendAll(rc, buf[:], flags)
}

func sendAll(rc syscall.RawConn, b []byte, flags int) error {
	off := 0
	var opErr error
	err := rc.Write(func(fd uintptr) bool {
		for off < len(b) {
			n, e := unix.SendmsgN(int(fd), b[off:], nil, nil, flags)
			if e == syscall.EAGAIN || e == syscall.EWOULDBLOCK {
				return false
			}
			if e != nil {
				opErr = e
				return true
			}
			if n == 0 {
				opErr = io.ErrShortWrite
				return true
			}
			off += n
		}
		return true
	})
	if err != nil {
		return err
	}
	return opErr
}
