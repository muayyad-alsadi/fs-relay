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
			verifyLargeListing(t, tc.c, n)
		})
	}
}

type listingCaller interface {
	Call(context.Context, string, wire.Params) (wire.Result, error)
}

func verifyLargeListing(t *testing.T, c listingCaller, want int) {
	t.Helper()
	ctx := context.Background()
	look, err := c.Call(ctx, wire.Lookup, wire.Params{Inode: 1, Name: "big"})
	if err != nil {
		t.Fatal(err)
	}
	seen, pages := fetchAllPages(t, c, look.Attr.Ino)
	if pages < 2 || len(seen) != want {
		t.Fatalf("pages=%d entries=%d, want >=2 pages and %d entries", pages, len(seen), want)
	}
	first, err := c.Call(ctx, wire.Readdir, wire.Params{Inode: look.Attr.Ino})
	if err != nil || first.Next == "" {
		t.Fatalf("first page: next=%q err=%v", first.Next, err)
	}
	if _, err := c.Call(ctx, wire.Releasedir, wire.Params{Inode: look.Attr.Ino, Cursor: first.Next}); err != nil {
		t.Fatalf("releasedir cursor: %v", err)
	}
	if _, err := c.Call(ctx, wire.Lookup, wire.Params{Inode: 1, Name: "big"}); err != nil {
		t.Fatalf("call after the listing: %v", err)
	}
}

func fetchAllPages(t *testing.T, c listingCaller, ino uint64) (map[string]struct{}, int) {
	t.Helper()
	seen := map[string]struct{}{}
	cursor := ""
	pages := 0
	for {
		res, err := c.Call(context.Background(), wire.Readdir, wire.Params{Inode: ino, Cursor: cursor})
		if err != nil {
			t.Fatalf("readdir page %d: %v", pages+1, err)
		}
		pages++
		if len(res.Entries) > wire.MaxDirPage {
			t.Fatalf("page %d has %d entries, want <= %d", pages, len(res.Entries), wire.MaxDirPage)
		}
		for _, e := range res.Entries {
			seen[e.Name] = struct{}{}
		}
		if res.Next == "" {
			return seen, pages
		}
		cursor = res.Next
	}
}
