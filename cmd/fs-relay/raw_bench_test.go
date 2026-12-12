package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"syscall"
	"testing"

	"fs-relay/internal/client"
	"fs-relay/internal/wire"
)

// BenchmarkRawRead reads one window of a file through /raw, as a mount
// does for a large read.
func BenchmarkRawRead(b *testing.B) {
	tree := newTestTree(b)
	hnd, _ := handler(tree, newHub(testToken))
	srv := httptest.NewServer(hnd)
	b.Cleanup(srv.Close)
	ctx := context.Background()
	raw, err := client.DialRaw(ctx, srv.URL, "demo", testToken)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = raw.Close() })
	file, err := tree.Call(ctx, wire.Create, wire.Params{Namespace: "demo", Inode: 1, Name: "a", Mode: 0o644, Flags: syscall.O_RDWR})
	if err != nil {
		b.Fatal(err)
	}
	body := bytes.Repeat([]byte("abcdefgh"), raw.Max()/8)
	if _, err := raw.Write(ctx, file.Fh, 0, body); err != nil {
		b.Fatal(err)
	}
	got := make([]byte, len(body))
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		if _, err := raw.ReadInto(ctx, file.Attr.Ino, 0, 0, got); err != nil {
			b.Fatal(err)
		}
	}
}
