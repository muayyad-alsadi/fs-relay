package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"fs-relay/internal/wire"

	"github.com/coder/websocket"
)

func TestEvictQueueCoalescesAndCollapses(t *testing.T) {
	q := newEvictQueue(4)
	q.start(context.Background())
	defer q.close()
	// Fill the 32-slot channel buffer and overflow the 4-entry pending cap
	// without reading a single event: push must never block.
	for i := range 60 {
		q.push(wire.Change{Parent: 1, Name: fmt.Sprintf("f-%d", i)})
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case ch := <-q.out:
			if ch.IsResync() {
				return
			}
		case <-deadline.C:
			t.Fatal("expected resync after pending queue overflow")
		}
	}
}

// TestWSEvictBurstDoesNotBlockReplies proves a burst of >32 evictions with a
// paused event consumer does not block Call replies on the websocket (L4).
func TestWSEvictBurstDoesNotBlockReplies(t *testing.T) {
	const burst = 100
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		hello, _ := wire.MarshalPub(wire.Pub{Client: "c-burst"})
		_ = conn.Write(r.Context(), websocket.MessageBinary, hello)
		for i := range burst {
			ev, _ := wire.MarshalPush(wire.Change{Parent: 1, Name: fmt.Sprintf("n-%d", i)})
			if err := conn.Write(r.Context(), websocket.MessageBinary, ev); err != nil {
				return
			}
		}
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		req, err := wire.DecodeRequestBuffer(data)
		if err != nil {
			return
		}
		rep, _ := wire.MarshalReply(req.ID, wire.Result{Written: 7})
		_ = conn.Write(r.Context(), websocket.MessageBinary, rep)
		<-stop
	}))
	defer func() {
		close(stop)
		srv.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sock, err := Dial(ctx, srv.URL, "demo", "testtoken")
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()

	// Do NOT drain sock.Events() while calling: replies must still arrive.
	res, err := sock.Call(ctx, wire.Getattr, wire.Params{Inode: 1})
	if err != nil {
		t.Fatalf("Call blocked behind eviction burst: %v", err)
	}
	if res.Written != 7 {
		t.Fatalf("Written = %d, want 7", res.Written)
	}
}

func TestEvictQueueMarksCoalescedDuplicates(t *testing.T) {
	q := newEvictQueue(8)
	q.push(wire.Change{Parent: 1, Name: "f"})
	q.push(wire.Change{Parent: 1, Name: "f"})
	q.push(wire.Change{Parent: 1, Name: "g"})
	first, ok := q.pop()
	if !ok || first.Name != "f" || !first.Coalesced {
		t.Fatalf("first = %+v ok=%v, want coalesced f", first, ok)
	}
	second, ok := q.pop()
	if !ok || second.Name != "g" || second.Coalesced {
		t.Fatalf("second = %+v ok=%v, want uncoalesced g", second, ok)
	}
	// Pushing the same name after popping a coalesced entry must deliver again.
	q.push(wire.Change{Parent: 1, Name: "f"})
	third, ok := q.pop()
	if !ok || third.Name != "f" || third.Coalesced {
		t.Fatalf("third = %+v ok=%v, want uncoalesced f", third, ok)
	}
}
