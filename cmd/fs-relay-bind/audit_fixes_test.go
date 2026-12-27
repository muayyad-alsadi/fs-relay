package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"fs-relay/internal/wire"

	"github.com/hanwen/go-fuse/v2/fuse"
)

type memFileCaller struct {
	mu     sync.Mutex
	data   []byte
	writes []wire.Params
}

func (c *memFileCaller) Releases() <-chan struct{} { return nil }

func (c *memFileCaller) Call(ctx context.Context, method string, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch method {
	case wire.Write:
		c.writeLocked(p.Offset, p.Data)
		return wire.Result{Written: uint32(len(p.Data))}, nil
	case wire.Getattr:
		a := wire.Attr{Ino: 1, Mode: syscall.S_IFREG | 0o644, Size: uint64(len(c.data))}
		return wire.Result{Attr: &a}, nil
	case wire.Read:
		return wire.Result{Data: c.readLocked(p.Offset, p.Size)}, nil
	default:
		return wire.Result{}, nil
	}
}

func (c *memFileCaller) writeLocked(off int64, data []byte) {
	end := int(off) + len(data)
	if end > len(c.data) {
		grown := make([]byte, end)
		copy(grown, c.data)
		c.data = grown
	}
	copy(c.data[off:], data)
	c.writes = append(c.writes, wire.Params{Offset: off, Data: append([]byte(nil), data...)})
}

func (c *memFileCaller) readLocked(off int64, size uint64) []byte {
	if off >= int64(len(c.data)) {
		return nil
	}
	end := min(int(off)+int(size), len(c.data))
	return append([]byte(nil), c.data[off:end]...)
}

func TestReadCancelPreservesOtherHandleWrites(t *testing.T) {
	c := &memFileCaller{}
	n := &node{c: c, ino: 1}
	writer := &handle{c: c, n: n, fh: 1, ino: 1}
	reader := &handle{c: c, n: n, fh: 2, ino: 1, local: true}

	if _, errno := writer.Write(context.Background(), []byte("hello"), 0); errno != 0 {
		t.Fatalf("write: %v", errno)
	}
	readCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, errno := reader.Read(readCtx, make([]byte, 16), 0); errno != syscall.EINTR {
		t.Fatalf("read errno = %v, want EINTR", errno)
	}
	if writer.wb.err != 0 {
		t.Fatalf("writer wb.err = %v, want 0", writer.wb.err)
	}
	if string(c.data) != "hello" {
		t.Fatalf("flushed data = %q, want %q", c.data, "hello")
	}
}

func TestReadAfterStatReturnsBufferedWrite(t *testing.T) {
	c := &memFileCaller{}
	n := &node{c: c, ino: 1}
	writer := &handle{c: c, n: n, fh: 1, ino: 1}

	if _, errno := writer.Write(context.Background(), []byte("hello"), 0); errno != 0 {
		t.Fatalf("write: %v", errno)
	}
	var out fuse.AttrOut
	if errno := n.Getattr(context.Background(), nil, &out); errno != 0 {
		t.Fatalf("getattr: %v", errno)
	}
	if out.Size != 5 {
		t.Fatalf("stat size = %d, want 5", out.Size)
	}

	reader := &handle{c: c, n: n, fh: 2, ino: 1, local: true}
	res, errno := reader.Read(context.Background(), make([]byte, 16), 0)
	if errno != 0 {
		t.Fatalf("read: %v", errno)
	}
	got, status := res.Bytes(nil)
	if status != 0 {
		t.Fatalf("result bytes: %v", status)
	}
	if string(got) != "hello" {
		t.Fatalf("read data = %q, want %q", got, "hello")
	}
}

func TestBindUpdateSkipsDowngrade(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/repos/muayyad-alsadi/fs-relay/releases/latest" {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(bindRelease{TagName: "v0.3.0"})
	}))
	t.Cleanup(srv.Close)

	bindBin := filepath.Join(t.TempDir(), "fs-relay-bind")
	if err := os.WriteFile(bindBin, []byte("v0.4.0"), 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := runBindSelfUpdate(context.Background(), bindUpdateConfig{
		CurrentVersion: "v0.4.0",
		APIBase:        srv.URL,
		ExePath:        bindBin,
		Stdout:         &out,
		Client:         srv.Client(),
	})
	if err != nil || hits != 1 || !strings.Contains(out.String(), "already up to date") {
		t.Fatalf("err=%v hits=%d out=%q", err, hits, out.String())
	}
}
