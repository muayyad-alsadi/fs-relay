package main

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"fs-relay/internal/client"
	"fs-relay/internal/wire"
)

type eventSource interface {
	Events() <-chan wire.Change
}

// When a mount falls behind, give cancels its stream, and some evictions can
// be lost. After the reconnect the mount must get a resync, so it drops the
// caches that only an eviction clears (docs/limits.md, L7). The test cancels
// the streams the same way give does when a queue is full.
func TestDroppedStreamEndsWithResync(t *testing.T) {
	transports := []struct {
		name string
		open func(t *testing.T, url string) eventSource
	}{
		{"websocket", func(t *testing.T, url string) eventSource {
			sock, err := client.Dial(context.Background(), url, "demo", testToken)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sock.Close() })
			return sock
		}},
		{"post", func(t *testing.T, url string) eventSource {
			c := &client.Client{URL: url, NS: "demo", Token: testToken}
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go func() { _ = c.Listen(ctx) }()
			return c
		}},
	}
	for _, tc := range transports {
		t.Run(tc.name, func(t *testing.T) {
			tree := newTestTree(t)
			t.Cleanup(func() { _ = tree.Close() })
			h := newHub(testToken)
			hnd, _ := handler(tree, h)
			srv := httptest.NewServer(hnd)
			t.Cleanup(srv.Close)
			mount := tc.open(t, srv.URL)
			waitMember(t, h, "demo")
			writer := &client.Client{URL: srv.URL, NS: "demo", Token: testToken}
			ctx := context.Background()
			if _, err := writer.Call(ctx, wire.Mkdir, wire.Params{Inode: 1, Name: "a", Mode: 0o755}); err != nil {
				t.Fatal(err)
			}
			if ch := nextEvent(t, mount); ch.IsResync() || ch.Name != "a" {
				t.Fatalf("first event %+v, want the eviction of a", ch)
			}
			cancelMembers(h, "demo")
			for {
				if nextEvent(t, mount).IsResync() {
					return
				}
			}
		})
	}
}

// waitMember returns once ns has a live stream, so no eviction is missed.
func waitMember(t *testing.T, h *hub, ns string) {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(10 * time.Second)
	for {
		h.mu.Lock()
		n := 0
		if r := h.rooms[ns]; r != nil {
			n = len(r.live)
		}
		h.mu.Unlock()
		if n > 0 {
			return
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("the mount never joined")
		}
	}
}

// cancelMembers ends every stream in ns, as give does on a full queue.
func cancelMembers(h *hub, ns string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.rooms[ns].live {
		m.cancel()
	}
}

func nextEvent(t *testing.T, src eventSource) wire.Change {
	t.Helper()
	return awaitEvict(t, recv(src.Events()))
}
