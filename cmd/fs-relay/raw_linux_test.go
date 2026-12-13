package main

import (
	"bytes"
	"context"
	"testing"

	"fs-relay/internal/local"
	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

func TestRawReadToPipe(t *testing.T) {
	raw, file := rawFile(t)
	body := rawWriteWindow(t, raw, file.Fh)
	// Read once into memory first, as the test did before the split. A
	// full window spliced on a cold connection can stall: many small socket
	// fragments fill the pipe slots before the bytes (see progress.md).
	if _, err := raw.ReadInto(context.Background(), file.Attr.Ino, 0, 0, make([]byte, len(body))); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		ino     uint64
		wantErr bool
	}{
		{"full window", file.Attr.Ino, false},
		{"unknown inode", 999999, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pipe, err := local.NewPipe(len(body) + wire.RawSpare)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pipe.Close() })
			m, err := raw.ReadToPipe(context.Background(), tt.ino, 0, 0, len(body), pipe.WriteFd())
			if tt.wantErr {
				if err == nil {
					t.Fatalf("pipe read %d, want error", m)
				}
				return
			}
			if err != nil || m != len(body) {
				t.Fatalf("pipe read %d %v", m, err)
			}
			if !bytes.Equal(drainPipe(t, pipe.ReadFd(), len(body)), body) {
				t.Fatal("pipe mismatch")
			}
		})
	}
}

func drainPipe(t *testing.T, fd, n int) []byte {
	t.Helper()
	got := make([]byte, n)
	for off := 0; off < n; {
		c, err := unix.Read(fd, got[off:])
		if err != nil || c == 0 {
			t.Fatalf("pipe body at %d %v", off, err)
		}
		off += c
	}
	return got
}
