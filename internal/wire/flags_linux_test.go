package wire

import (
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// On Linux the wire numbers are the host numbers, so every conversion is
// the identity.
func TestLinuxWireNumbersAreHost(t *testing.T) {
	tests := []struct {
		name       string
		wire, host uint32
	}{
		{"accmode", OpenAccMode, syscall.O_ACCMODE},
		{"create", OpenCreate, syscall.O_CREAT},
		{"excl", OpenExcl, syscall.O_EXCL},
		{"trunc", OpenTrunc, syscall.O_TRUNC},
		{"append", OpenAppend, syscall.O_APPEND},
		{"dsync", OpenDSync, syscall.O_DSYNC},
		{"sync", OpenSync, syscall.O_SYNC},
		{"noreplace", RenameNoReplace, unix.RENAME_NOREPLACE},
		{"exchange", RenameExchange, unix.RENAME_EXCHANGE},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.wire != tt.host {
				t.Fatalf("wire %#x, host %#x", tt.wire, tt.host)
			}
			if got := OpenToWire(tt.host); got != tt.host {
				t.Fatalf("OpenToWire(%#x) = %#x", tt.host, got)
			}
			if got := RenameToWire(tt.host); got != tt.host {
				t.Fatalf("RenameToWire(%#x) = %#x", tt.host, got)
			}
		})
	}
}

func TestLinuxErrnoIsIdentity(t *testing.T) {
	for _, e := range []syscall.Errno{syscall.ENOENT, syscall.EAGAIN, syscall.ENODATA, syscall.EOPNOTSUPP} {
		if got := ErrnoToWire(e); got != uint32(e) {
			t.Fatalf("ErrnoToWire(%v) = %d", e, got)
		}
		if got := ErrnoFromWire(uint32(e)); got != e {
			t.Fatalf("ErrnoFromWire(%d) = %v", e, got)
		}
	}
}
