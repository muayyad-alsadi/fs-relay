package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

const rawConns = 8

// Raw carries large reads and writes on upgraded connections, one transfer per connection at a time.
type Raw struct {
	host     string
	path     string
	token    string
	clientID atomic.Pointer[string]
	gen      atomic.Uint64
	min      int
	max      int
	idle     chan *net.TCPConn
	slots    chan struct{}
	done     chan struct{}
	once     sync.Once
}

// DialRaw opens one raw connection and learns the server's size window.
func DialRaw(ctx context.Context, baseURL, ns, token string) (*Raw, error) {
	return DialRawWithClient(ctx, baseURL, ns, token, "")
}

// DialRawWithClient opens one raw connection carrying a server-signed client ID.
func DialRawWithClient(ctx context.Context, baseURL, ns, token, clientID string) (*Raw, error) {
	if err := wire.CheckNS(ns); err != nil {
		return nil, err
	}
	if err := wire.CheckToken(token); err != nil {
		return nil, err
	}
	host, path, err := rawEndpoint(baseURL, ns)
	if err != nil {
		return nil, err
	}
	r := &Raw{
		host:  host,
		path:  path,
		token: token,
		idle:  make(chan *net.TCPConn, rawConns),
		slots: make(chan struct{}, rawConns),
		done:  make(chan struct{}),
	}
	r.clientID.Store(&clientID)
	c, min, max, err := r.handshake(ctx)
	if err != nil {
		return nil, err
	}
	r.min, r.max = min, max
	r.slots <- struct{}{}
	r.idle <- c
	return r, nil
}

// Min is the smallest transfer the mount should send on this path.
func (r *Raw) Min() int { return r.min }

// Max is the largest transfer one frame may carry.
func (r *Raw) Max() int { return r.max }

// ResetClient updates the server-signed client ID and drops idle raw sockets
// so subsequent transfers re-pair with the current backend after a reconnect.
func (r *Raw) ResetClient(clientID string) {
	id := clientID
	r.clientID.Store(&id)
	r.gen.Add(1)
	r.drainIdle()
}

func (r *Raw) drainIdle() {
	for {
		select {
		case c := <-r.idle:
			c.Close()
			<-r.slots
		default:
			return
		}
	}
}

// Close closes idle connections. A transfer already running finishes on its own.
func (r *Raw) Close() error {
	r.once.Do(func() { close(r.done) })
	r.drainIdle()
	return nil
}

// ReadInto reads a reply into dest. dest must hold the requested length.
func (r *Raw) ReadInto(ctx context.Context, ino, fh uint64, off int64, dest []byte) (int, error) {
	return r.exchange(ctx, wire.RawRead, ino, fh, off, len(dest), dest, 0)
}

// Write sends data at off and returns the count the server stored.
func (r *Raw) Write(ctx context.Context, fh uint64, off int64, data []byte) (int, error) {
	return r.exchange(ctx, wire.RawWrite, 0, fh, off, len(data), data, 0)
}

func (r *Raw) exchange(ctx context.Context, op uint16, ino, fh uint64, off int64, n int, buf []byte, pipeW int) (int, error) {
	c, gen, err := r.get(ctx)
	if err != nil {
		return 0, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Unix(1, 0)) })
	got, err := transfer(ctx, c, op, ino, fh, off, n, buf, pipeW)
	fired := !stop()
	_ = c.SetDeadline(time.Time{})
	r.put(c, gen, !fired && (err == nil || isWire(err)))
	return got, err
}

func transfer(ctx context.Context, c *net.TCPConn, op uint16, ino, fh uint64, off int64, n int, buf []byte, pipeW int) (int, error) {
	if err := writeReq(c, op, ino, fh, off, n, buf); err != nil {
		return 0, err
	}
	rep, err := readRep(c)
	if err != nil {
		return 0, err
	}
	if rep.Errno != 0 {
		e := wire.ErrnoFromWire(rep.Errno)
		return 0, &wire.Error{Code: rep.Errno, Message: e.Error()}
	}
	if op == wire.RawWrite {
		return int(rep.Length), nil
	}
	return readBody(ctx, c, int(rep.Length), buf, pipeW)
}

func writeReq(c *net.TCPConn, op uint16, ino, fh uint64, off int64, n int, payload []byte) error {
	var hdr [wire.RawReqLen]byte
	if err := wire.PutRawRequest(hdr[:], wire.RawRequest{Op: op, Inode: ino, Fh: fh, Offset: off, Length: uint32(n)}); err != nil {
		return err
	}
	if op != wire.RawWrite {
		_, err := c.Write(hdr[:])
		return err
	}
	bufs := net.Buffers{hdr[:], payload}
	_, err := bufs.WriteTo(c)
	return err
}

func readRep(c *net.TCPConn) (wire.RawReply, error) {
	var buf [wire.RawRepLen]byte
	if _, err := io.ReadFull(c, buf[:]); err != nil {
		return wire.RawReply{}, err
	}
	return wire.ParseRawReply(buf[:])
}

func readBody(ctx context.Context, c *net.TCPConn, n int, dest []byte, pipeW int) (int, error) {
	if pipeW != 0 {
		return spliceToPipe(ctx, c, pipeW, n)
	}
	if n > len(dest) {
		return 0, fmt.Errorf("raw read: short buffer")
	}
	if _, err := io.ReadFull(c, dest[:n]); err != nil {
		return 0, err
	}
	return n, nil
}

func dupFD(c syscall.Conn) (int, error) {
	sc, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	var fd int
	var opErr error
	err = sc.Control(func(s uintptr) {
		fd, opErr = unix.Dup(int(s))
	})
	if err != nil {
		return -1, err
	}
	return fd, opErr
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

func isWire(err error) bool {
	var w *wire.Error
	return errors.As(err, &w)
}

func (r *Raw) get(ctx context.Context) (*net.TCPConn, uint64, error) {
	gen := r.gen.Load()
	select {
	case <-r.done:
		return nil, 0, net.ErrClosed
	case c := <-r.idle:
		if r.gen.Load() == gen {
			return c, gen, nil
		}
		c.Close()
		<-r.slots
	default:
	}
	gen = r.gen.Load()
	select {
	case <-r.done:
		return nil, 0, net.ErrClosed
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	case c := <-r.idle:
		if r.gen.Load() == gen {
			return c, gen, nil
		}
		c.Close()
		<-r.slots
		return r.get(ctx)
	case r.slots <- struct{}{}:
		c, _, _, err := r.handshake(ctx)
		if err != nil {
			<-r.slots
			return nil, 0, err
		}
		return c, gen, nil
	}
}

func (r *Raw) put(c *net.TCPConn, gen uint64, keep bool) {
	if !keep || gen != r.gen.Load() {
		c.Close()
		<-r.slots
		return
	}
	select {
	case <-r.done:
		c.Close()
		<-r.slots
	case r.idle <- c:
	}
}

func (r *Raw) handshake(ctx context.Context) (*net.TCPConn, int, int, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", r.host)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("raw dial: %w", err)
	}
	tcp := c.(*net.TCPConn)
	var cid string
	if p := r.clientID.Load(); p != nil {
		cid = *p
	}
	if err := writeUpgrade(tcp, r.host, r.path, r.token, cid); err != nil {
		tcp.Close()
		return nil, 0, 0, err
	}
	min, max, err := readSwitch(tcp)
	if err != nil {
		tcp.Close()
		return nil, 0, 0, err
	}
	return tcp, min, max, nil
}

func writeUpgrade(c net.Conn, host, path, token, clientID string) error {
	clientLine := ""
	if clientID != "" {
		clientLine = "Fsr-Client: " + clientID + "\r\n"
	}
	_, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\n%s: %s %s\r\n%sConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", path, host, wire.TokenHeader, wire.TokenScheme, token, clientLine, wire.RawProtocol)
	return err
}

func readSwitch(c net.Conn) (int, int, error) {
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("raw upgrade: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return 0, 0, statusErr("raw upgrade", resp.StatusCode, raw)
	}
	if br.Buffered() != 0 {
		return 0, 0, fmt.Errorf("raw upgrade: buffered body")
	}
	min, err := atoiHeader(resp, "Fsr-Raw-Min")
	if err != nil {
		return 0, 0, err
	}
	max, err := atoiHeader(resp, "Fsr-Raw-Max")
	if err != nil {
		return 0, 0, err
	}
	return min, max, nil
}

func atoiHeader(resp *http.Response, name string) (int, error) {
	var n int
	if _, err := fmt.Sscan(resp.Header.Get(name), &n); err != nil || n <= 0 {
		return 0, fmt.Errorf("raw upgrade: %s", name)
	}
	return n, nil
}

func rawEndpoint(base, ns string) (string, string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", "", fmt.Errorf("url: %w", err)
	}
	if u.Scheme != "http" || u.Host == "" {
		return "", "", fmt.Errorf("url scheme %q", u.Scheme)
	}
	return u.Host, "/raw/" + url.PathEscape(ns), nil
}
