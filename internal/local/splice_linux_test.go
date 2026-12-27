package local

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

func TestSpliceRoundTrip(t *testing.T) {
	tr, _ := newTree(t)
	file := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	pipe, err := NewPipe(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pipe.Close() })
	body := []byte("hello!!")
	if _, err := unix.Write(pipe.WriteFd(), body); err != nil {
		t.Fatal(err)
	}
	n, err := tr.SpliceWrite(context.Background(), "demo", file.Fh, 3, pipe, len(body))
	if err != nil || n != len(body) {
		t.Fatalf("write %d %v", n, err)
	}
	m, err := tr.SpliceRead(context.Background(), "demo", file.Attr.Ino, 0, 0, 100, pipe)
	if err != nil || m != 3+len(body) {
		t.Fatalf("read %d %v", m, err)
	}
	got := make([]byte, m)
	if _, err := unix.Read(pipe.ReadFd(), got); err != nil {
		t.Fatal(err)
	}
	if string(got[3:]) != "hello!!" {
		t.Fatalf("body %q", got)
	}
	_, err = tr.SpliceWrite(context.Background(), "demo", 99, 0, pipe, 1)
	if errnoOf(t, err) != syscall.EBADF {
		t.Fatalf("fh %v", err)
	}
	checkPipeReset(t, pipe)
	if _, err := tr.BlockSize(); err != nil {
		t.Fatal(err)
	}
	if PipeCapacity(1<<20) < 64<<10 {
		t.Fatal("pipe capacity")
	}
}

func checkPipeReset(t *testing.T, pipe *Pipe) {
	t.Helper()
	if _, err := unix.Write(pipe.WriteFd(), []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err := pipe.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(pipe.ReadFd(), true); err != nil {
		t.Fatal(err)
	}
	c, err := unix.Read(pipe.ReadFd(), make([]byte, 8))
	if c > 0 || !errors.Is(err, syscall.EAGAIN) {
		t.Fatalf("after reset %d %v", c, err)
	}
}

func TestSpliceMovePipeCapacity(t *testing.T) {
	pipe, err := NewPipe(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pipe.Close() })
	if pipe.Cap() <= wire.RawSpare {
		t.Fatalf("pipe %d", pipe.Cap())
	}
	if err := moveN(t, pipe, pipe.Cap()-wire.RawSpare); err != nil {
		t.Fatalf("under capacity: %v", err)
	}
	if err := pipe.Reset(); err != nil {
		t.Fatal(err)
	}
	err = moveN(t, pipe, pipe.Cap())
	if err != nil && !strings.Contains(err.Error(), "stalled") {
		t.Fatal(err)
	}
}

func nonblockSocketpair(t *testing.T) [2]int {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		if err := unix.SetNonblock(fd, true); err != nil {
			t.Fatal(err)
		}
	}
	return fds
}

func moveN(t *testing.T, pipe *Pipe, n int) error {
	t.Helper()
	fds := nonblockSocketpair(t)
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])
	go writeAll(fds[0], bytes.Repeat([]byte("z"), n))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch := make(chan error, 1)
	go func() {
		ch <- wire.SpliceMove(ctx, fds[1], pipe.WriteFd(), n, fds[1], unix.POLLIN)
	}()
	select {
	case err := <-ch:
		return err
	case <-time.After(4 * time.Second):
		t.Fatal("splice hung")
	}
	return nil
}

func writeAll(fd int, body []byte) {
	off := 0
	for off < len(body) {
		n, err := unix.Write(fd, body[off:])
		if err != nil {
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) {
				continue
			}
			return
		}
		off += n
	}
}

func TestSpliceMoveWaits(t *testing.T) {
	fds := nonblockSocketpair(t)
	pipe, err := NewPipe(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pipe.Close() })
	body := bytes.Repeat([]byte("q"), 200_000)
	done := make(chan struct{})
	go func() {
		defer close(done)
		writeAll(fds[0], body)
		unix.Close(fds[0])
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := wire.SpliceMove(ctx, fds[1], pipe.WriteFd(), len(body), fds[1], unix.POLLIN); err != nil {
		t.Fatal(err)
	}
	<-done
	unix.Close(fds[1])
	got := make([]byte, len(body))
	for n := 0; n < len(got); {
		c, err := unix.Read(pipe.ReadFd(), got[n:])
		if err != nil {
			t.Fatal(err)
		}
		n += c
	}
	if !bytes.Equal(got, body) {
		t.Fatal("mismatch")
	}
}

func TestSpliceMoveSmallChunksFallback(t *testing.T) {
	fds := nonblockSocketpair(t)
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])

	pipe, err := NewPipe(4096)
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()

	const total = 128 << 10
	want := make([]byte, total)
	for i := range want {
		want[i] = byte(i*31 + 7)
	}

	go func() {
		for off := 0; off < len(want); {
			end := min(off+1448, len(want))
			writeAll(fds[0], want[off:end])
			off = end
		}
	}()

	gotCh := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 0, total)
		tmp := make([]byte, 8192)
		for len(buf) < total {
			n, rerr := unix.Read(pipe.ReadFd(), tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
			}
			if rerr != nil && !errors.Is(rerr, syscall.EINTR) && !errors.Is(rerr, syscall.EAGAIN) {
				break
			}
		}
		gotCh <- buf
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := wire.SpliceMove(ctx, fds[1], pipe.WriteFd(), total, fds[1], unix.POLLIN); err != nil {
		t.Fatalf("SpliceMove small chunks: %v", err)
	}
	got := <-gotCh
	if !bytes.Equal(got, want) {
		t.Fatalf("transferred %d bytes (mismatch)", len(got))
	}
}
