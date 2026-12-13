package local

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"fs-relay/internal/wire"
)

func checkRawErr(t *testing.T, op string, err, want error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded, want error", op)
	}
	if want != nil && !errors.Is(err, want) {
		t.Fatalf("%s err %v, want %v", op, err, want)
	}
}

func TestDarwinRawReadWrite(t *testing.T) {
	tr, _ := newTree(t)
	file := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	body := []byte("hello raw")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	t.Run("write", func(t *testing.T) { testDarwinRawWrites(t, tr, file, body, canceled) })
	t.Run("read", func(t *testing.T) { testDarwinRawReads(t, tr, file, body, canceled) })
}

func testDarwinRawWrites(t *testing.T, tr *Tree, file wire.Result, body []byte, canceled context.Context) {
	t.Helper()
	tests := []struct {
		name    string
		ctx     context.Context
		fh      uint64
		wantErr error
		anyErr  bool
	}{
		{"valid handle", context.Background(), file.Fh, nil, false},
		{"invalid handle", context.Background(), 99, nil, true},
		{"canceled context", canceled, file.Fh, context.Canceled, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, err := tr.WriteAt(tt.ctx, "demo", tt.fh, 2, body)
			if tt.anyErr {
				checkRawErr(t, "write", err, tt.wantErr)
				return
			}
			if err != nil || n != len(body) {
				t.Fatalf("write %d %v", n, err)
			}
		})
	}
}

func testDarwinRawReads(t *testing.T, tr *Tree, file wire.Result, body []byte, canceled context.Context) {
	t.Helper()
	tests := []struct {
		name    string
		ctx     context.Context
		ino, fh uint64
		wantErr error
		anyErr  bool
	}{
		{"by inode", context.Background(), file.Attr.Ino, 0, nil, false},
		{"by handle only", context.Background(), 0, file.Fh, nil, false},
		{"invalid handle", context.Background(), 0, 99, nil, true},
		{"invalid inode", context.Background(), 9999, 0, nil, true},
		{"canceled context", canceled, file.Attr.Ino, 0, context.Canceled, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := make([]byte, 64)
			m, err := tr.ReadAt(tt.ctx, "demo", tt.ino, tt.fh, 2, got)
			if tt.anyErr {
				checkRawErr(t, "read", err, tt.wantErr)
				return
			}
			if err != nil || !bytes.Equal(got[:m], body) {
				t.Fatalf("read %q %v", got[:m], err)
			}
		})
	}
}

func TestDarwinSetattrFHAfterRename(t *testing.T) {
	tr, dir := newTree(t)
	file := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	call(t, tr, wire.Rename, wire.Params{Inode: 1, Name: "a", NewInode: 1, NewName: "b"})
	other := filepath.Join(dir, "demo", "a")
	if err := os.WriteFile(other, []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2020, 5, 6, 7, 8, 9, 0, time.UTC).UnixNano()
	res := call(t, tr, wire.Setattr, wire.Params{
		Inode: file.Attr.Ino,
		Fh:    file.Fh,
		Valid: wire.SetFH | wire.SetMtime,
		Mtime: want,
	})
	if res.Attr.Mtime != want {
		t.Fatalf("fh mtime %d, want %d", res.Attr.Mtime, want)
	}
	after, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("replacement mtime changed: %v -> %v", before.ModTime(), after.ModTime())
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
