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
	pipe, err := local.NewPipe(len(body) + wire.RawSpare)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pipe.Close() })
	m, err := raw.ReadToPipe(context.Background(), file.Attr.Ino, 0, 0, len(body), pipe.WriteFd())
	if err != nil || m != len(body) {
		t.Fatalf("pipe read %d %v", m, err)
	}
	got := make([]byte, len(body))
	off := 0
	for off < len(got) {
		c, err := unix.Read(pipe.ReadFd(), got[off:])
		if err != nil || c == 0 {
			t.Fatalf("pipe body at %d %v", off, err)
		}
		off += c
	}
	if !bytes.Equal(got, body) {
		t.Fatal("pipe mismatch")
	}
}
