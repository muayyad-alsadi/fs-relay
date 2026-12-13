package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"fs-relay/internal/client"
	"fs-relay/internal/wire"
)

// A listing reply larger than MaxBody must reach the mount over both
// transports. MaxBody guards requests only (docs/limits.md, L1).
func TestListingLargerThanMaxBody(t *testing.T) {
	tree, dir := newTestTreeDir(t)
	big := filepath.Join(dir, "demo", "big")
	if err := os.MkdirAll(big, 0o755); err != nil {
		t.Fatal(err)
	}
	const n = 20000
	for i := range n {
		name := filepath.Join(big, fmt.Sprintf("entry-%016d-xxxx", i))
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(newHandler(tree, testToken))
	t.Cleanup(srv.Close)
	sock, err := client.Dial(context.Background(), srv.URL, "demo", testToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.Close() })

	callers := []struct {
		name string
		c    interface {
			Call(context.Context, string, wire.Params) (wire.Result, error)
		}
	}{
		{"post", &client.Client{URL: srv.URL, NS: "demo", Token: testToken}},
		{"websocket", sock},
	}
	for _, tc := range callers {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			look, err := tc.c.Call(ctx, wire.Lookup, wire.Params{Inode: 1, Name: "big"})
			if err != nil {
				t.Fatal(err)
			}
			res, err := tc.c.Call(ctx, wire.Readdir, wire.Params{Inode: look.Attr.Ino})
			if err != nil {
				t.Fatalf("readdir: %v", err)
			}
			if len(res.Entries) < n {
				t.Fatalf("got %d entries, want at least %d", len(res.Entries), n)
			}
			// The session must still work after the large reply.
			if _, err := tc.c.Call(ctx, wire.Lookup, wire.Params{Inode: 1, Name: "big"}); err != nil {
				t.Fatalf("call after the listing: %v", err)
			}
		})
	}
}
