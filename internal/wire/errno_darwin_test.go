package wire

import (
	"syscall"
	"testing"
)

// Every Linux code in the table survives a trip to macOS and back.
func TestDarwinErrnoRoundTrip(t *testing.T) {
	for code := range linuxErrno {
		if got := ErrnoToWire(ErrnoFromWire(code)); got != code {
			t.Fatalf("code %d: back as %d", code, got)
		}
	}
}

func TestDarwinErrnoToWire(t *testing.T) {
	tests := []struct {
		name string
		e    syscall.Errno
		want uint32
	}{
		{"EAGAIN", syscall.EAGAIN, 11},
		{"EDEADLK", syscall.EDEADLK, 35},
		{"success", 0, 0},
		{"ENOATTR", syscall.ENOATTR, 61},
		{"ENODATA", syscall.ENODATA, 61},
		{"ENOTSUP", syscall.ENOTSUP, 95},
		{"EOPNOTSUPP", syscall.EOPNOTSUPP, 95},
		{"no Linux code", syscall.EAUTH, codeEIO},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ErrnoToWire(tt.e); got != tt.want {
				t.Fatalf("ErrnoToWire(%v) = %d, want %d", tt.e, got, tt.want)
			}
		})
	}
}

func TestDarwinErrnoFromWireUnknownIsEIO(t *testing.T) {
	for _, code := range []uint32{9999, 41, 133} {
		if got := ErrnoFromWire(code); got != syscall.EIO {
			t.Fatalf("code %d = %v, want EIO", code, got)
		}
	}
}
