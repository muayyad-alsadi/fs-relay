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
	wfile := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "w", Mode: 0o644, Flags: syscall.O_RDWR})
	rfile := call(t, tr, wire.Create, wire.Params{Inode: 1, Name: "r", Mode: 0o644, Flags: syscall.O_RDWR})
	body := []byte("hello raw")
	if n, err := tr.WriteAt(context.Background(), "demo", rfile.Fh, 2, body); err != nil || n != len(body) {
		t.Fatalf("seed read fixture: %d %v", n, err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name    string
		run     func() error
		wantErr error
		anyErr  bool
	}{
		{"write/valid handle", func() error { return checkDarwinWrite(t, tr, context.Background(), wfile.Fh, body) }, nil, false},
		{"write/invalid handle", func() error { _, err := tr.WriteAt(context.Background(), "demo", 99, 2, body); return err }, nil, true},
		{"write/canceled context", func() error { _, err := tr.WriteAt(canceled, "demo", wfile.Fh, 2, body); return err }, context.Canceled, true},
		{"read/by inode", func() error { return checkDarwinRead(t, tr, context.Background(), rfile.Attr.Ino, 0, body) }, nil, false},
		{"read/by handle only", func() error { return checkDarwinRead(t, tr, context.Background(), 0, rfile.Fh, body) }, nil, false},
		{"read/invalid handle", func() error {
			_, err := tr.ReadAt(context.Background(), "demo", 0, 99, 2, make([]byte, 64))
			return err
		}, nil, true},
		{"read/invalid inode", func() error {
			_, err := tr.ReadAt(context.Background(), "demo", 9999, 0, 2, make([]byte, 64))
			return err
		}, nil, true},
		{"read/canceled context", func() error {
			_, err := tr.ReadAt(canceled, "demo", rfile.Attr.Ino, 0, 2, make([]byte, 64))
			return err
		}, context.Canceled, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run()
			if tt.anyErr {
				checkRawErr(t, tt.name, err, tt.wantErr)
				return
			}
			if err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
		})
	}
}

func checkDarwinWrite(t *testing.T, tr *Tree, ctx context.Context, fh uint64, body []byte) error {
	t.Helper()
	n, err := tr.WriteAt(ctx, "demo", fh, 2, body)
	if err == nil && n != len(body) {
		t.Fatalf("write %d, want %d", n, len(body))
	}
	return err
}

func checkDarwinRead(t *testing.T, tr *Tree, ctx context.Context, ino, fh uint64, want []byte) error {
	t.Helper()
	got := make([]byte, 64)
	m, err := tr.ReadAt(ctx, "demo", ino, fh, 2, got)
	if err == nil && !bytes.Equal(got[:m], want) {
		t.Fatalf("read %q, want %q", got[:m], want)
	}
	return err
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
	want := time.Date(2020, 5, 6, 7, 8, 9, 123456789, time.UTC).UnixNano()
	res := call(t, tr, wire.Setattr, wire.Params{
		Inode: file.Attr.Ino,
		Fh:    file.Fh,
		Valid: wire.SetFH | wire.SetMtime,
		Mtime: want,
	})
	if res.Attr.Mtime != want {
		t.Fatalf("fh mtime %d, want %d", res.Attr.Mtime, want)
	}
	wantAt := time.Date(2021, 1, 2, 3, 4, 5, 987654321, time.UTC).UnixNano()
	res = call(t, tr, wire.Setattr, wire.Params{
		Inode: file.Attr.Ino,
		Fh:    file.Fh,
		Valid: wire.SetFH | wire.SetAtime,
		Atime: wantAt,
	})
	if res.Attr.Mtime != want || res.Attr.Atime != wantAt {
		t.Fatalf("atime-only setattr: mtime %d (want %d), atime %d (want %d)", res.Attr.Mtime, want, res.Attr.Atime, wantAt)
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
