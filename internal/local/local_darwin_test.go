package local

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"fs-relay/internal/wire"
)

func TestDarwinRawReadWrite(t *testing.T) {
	tr, _ := newTree(t)
	ctx := context.Background()
	file := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	body := []byte("hello raw")
	n, err := tr.WriteAt(ctx, "demo", file.Fh, 2, body)
	if err != nil || n != len(body) {
		t.Fatalf("write %d %v", n, err)
	}
	got := make([]byte, 64)
	m, err := tr.ReadAt(ctx, "demo", file.Attr.Ino, 0, 2, got)
	if err != nil || !bytes.Equal(got[:m], body) {
		t.Fatalf("read %q %v", got[:m], err)
	}
	if _, err := tr.WriteAt(ctx, "demo", 99, 0, body); err == nil {
		t.Fatal("write to a bad handle")
	}
}

func TestDarwinFdPath(t *testing.T) {
	dir := t.TempDir()
	want := filepath.Join(dir, "Name")
	f, err := os.Create(want)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := fdPath(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(want)
	if err != nil {
		t.Fatal(err)
	}
	if got != real {
		t.Fatalf("fdPath %q, want %q", got, real)
	}
}
