package local

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Pipe is one kernel pipe used to move bytes with splice.
type Pipe struct {
	r, w int
	size int
}

// NewPipe creates a pipe of at least size bytes, or the largest the kernel allows.
func NewPipe(size int) (*Pipe, error) {
	var fds [2]int
	if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
		return nil, fmt.Errorf("pipe: %w", err)
	}
	got, err := unix.FcntlInt(uintptr(fds[0]), unix.F_SETPIPE_SZ, size)
	if err != nil {
		got, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETPIPE_SZ, 0)
	}
	if err != nil || got <= 0 {
		unix.Close(fds[0])
		unix.Close(fds[1])
		if err == nil {
			err = fmt.Errorf("pipe size")
		}
		return nil, fmt.Errorf("pipe: %w", err)
	}
	return &Pipe{r: fds[0], w: fds[1], size: got}, nil
}

// PipeCapacity reports the pipe size the kernel grants for want, falling back to 64 KiB.
func PipeCapacity(want int) int {
	p, err := NewPipe(want)
	if err != nil {
		return 64 << 10
	}
	defer p.Close()
	return p.Cap()
}

// ReadFd is the read end.
func (p *Pipe) ReadFd() int { return p.r }

// WriteFd is the write end.
func (p *Pipe) WriteFd() int { return p.w }

// Cap is the pipe's capacity in bytes.
func (p *Pipe) Cap() int { return p.size }

// Reset drops any buffered bytes and keeps the same capacity.
func (p *Pipe) Reset() error {
	size := p.size
	p.Close()
	n, err := NewPipe(size)
	if err != nil {
		return err
	}
	*p = *n
	return nil
}

// Close closes both ends. A second call is a no-op.
func (p *Pipe) Close() error {
	var err error
	if p.r >= 0 {
		err = unix.Close(p.r)
		p.r = -1
	}
	if p.w >= 0 {
		if e := unix.Close(p.w); err == nil {
			err = e
		}
		p.w = -1
	}
	return err
}
