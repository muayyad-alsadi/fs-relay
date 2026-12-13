package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"syscall"
	"testing"
	"time"

	"fs-relay/internal/client"
	"fs-relay/internal/wire"
)

func TestRawRoundTrip(t *testing.T) {
	tree := newTestTree(t)
	t.Cleanup(func() { _ = tree.Close() })
	hnd, _ := handler(tree, newHub(testToken))
	srv := httptest.NewServer(hnd)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	raw, err := client.DialRaw(ctx, srv.URL, "demo", testToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if raw.Min() <= 0 || raw.Max() < raw.Min() {
		t.Fatalf("limits %d %d", raw.Min(), raw.Max())
	}
	file, err := tree.Call(ctx, wire.Create, wire.Params{Namespace: "demo", Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("xyz"), 30)
	n, err := raw.Write(ctx, file.Fh, 0, body)
	if err != nil || n != len(body) {
		t.Fatalf("write %d %v", n, err)
	}
	got := make([]byte, len(body))
	m, err := raw.ReadInto(ctx, file.Attr.Ino, 0, 0, got)
	if err != nil || m != len(body) || !bytes.Equal(got, body) {
		t.Fatalf("read %d %q %v", m, got, err)
	}
	_, err = raw.Write(ctx, 99, 0, []byte("nope"))
	var werr *wire.Error
	if !errors.As(err, &werr) || werr.Code != wire.ErrnoToWire(syscall.EBADF) {
		t.Fatalf("errno %v", err)
	}
	n, err = raw.Write(ctx, file.Fh, int64(len(body)), []byte("!"))
	if err != nil || n != 1 {
		t.Fatalf("after errno %d %v", n, err)
	}
}

// rawFile starts a server, dials /raw, and creates the file "a".
func rawFile(t testing.TB) (*client.Raw, wire.Result) {
	t.Helper()
	tree := newTestTree(t)
	hnd, _ := handler(tree, newHub(testToken))
	srv := httptest.NewServer(hnd)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	raw, err := client.DialRaw(ctx, srv.URL, "demo", testToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	file, err := tree.Call(ctx, wire.Create, wire.Params{Namespace: "demo", Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	if err != nil {
		t.Fatal(err)
	}
	return raw, file
}

// rawWriteWindow writes one full window of the file through /raw.
func rawWriteWindow(t testing.TB, raw *client.Raw, fh uint64) []byte {
	t.Helper()
	body := bytes.Repeat([]byte("abcdefgh"), raw.Max()/8)
	n, err := raw.Write(context.Background(), fh, 0, body)
	if err != nil || n != len(body) {
		t.Fatalf("write %d %v", n, err)
	}
	return body
}

func TestRawLargeWrite(t *testing.T) {
	raw, file := rawFile(t)
	body := rawWriteWindow(t, raw, file.Fh)
	got := make([]byte, len(body))
	m, err := raw.ReadInto(context.Background(), file.Attr.Ino, 0, 0, got)
	if err != nil || m != len(body) || !bytes.Equal(got, body) {
		t.Fatalf("read %d %v equal=%v", m, err, bytes.Equal(got, body))
	}
}

// A raw write evicts the name, also when it fails: a failed write may
// have stored some bytes.
func TestRawEvict(t *testing.T) {
	tests := []struct {
		name    string
		flags   uint32
		wantErr bool
	}{
		{"write", syscall.O_RDWR, false},
		{"failed write", syscall.O_RDONLY, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree := newTestTree(t)
			t.Cleanup(func() { _ = tree.Close() })
			hnd, _ := handler(tree, newHub(testToken))
			srv := httptest.NewServer(hnd)
			t.Cleanup(srv.Close)
			ctx := context.Background()
			joined := dialJoin(t, srv.Client(), srv.URL, "")
			defer joined.cancel()
			file, err := tree.Call(ctx, wire.Create, wire.Params{Namespace: "demo", Inode: 1, Name: "a", Mode: 0o644, Flags: tt.flags})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := client.DialRaw(ctx, srv.URL, "demo", testToken)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = raw.Close() })
			if _, err := raw.Write(ctx, file.Fh, 0, []byte("hi")); (err != nil) != tt.wantErr {
				t.Fatalf("write: %v, want an error: %v", err, tt.wantErr)
			}
			if got := awaitEvict(t, joined.lines); got.Name != "a" {
				t.Fatalf("write %+v", got)
			}
		})
	}
}

func TestRawNoUpgrade(t *testing.T) {
	tree := newTestTree(t)
	t.Cleanup(func() { _ = tree.Close() })
	hnd, _ := handler(tree, newHub(testToken))
	srv := httptest.NewServer(hnd)
	t.Cleanup(srv.Close)
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/raw/demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestRawPoolAndCancel(t *testing.T) {
	tree := newTestTree(t)
	t.Cleanup(func() { _ = tree.Close() })
	hnd, _ := handler(tree, newHub(testToken))
	srv := httptest.NewServer(hnd)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	raw, err := client.DialRaw(ctx, srv.URL, "demo", testToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	file, err := tree.Call(ctx, wire.Create, wire.Params{Namespace: "demo", Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			buf := []byte{byte(i)}
			if _, err := raw.Write(ctx, file.Fh, int64(i), buf); err != nil {
				t.Errorf("write %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := raw.ReadInto(dead, file.Attr.Ino, 0, 0, []byte{0}); err == nil {
		t.Fatal("cancelled read succeeded")
	}
	got := make([]byte, 1)
	if _, err := raw.ReadInto(ctx, file.Attr.Ino, 0, 0, got); err != nil {
		t.Fatal(err)
	}
}
