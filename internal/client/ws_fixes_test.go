package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fs-relay/internal/wire"

	"github.com/coder/websocket"
)

func TestReconnectSurvivesDropBeforeHello(t *testing.T) {
	var attempt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempt.Add(1)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		if n == 2 {
			_ = conn.Close(websocket.StatusGoingAway, "drop before hello")
			return
		}
		if err := greet(conn); err != nil {
			return
		}
		if n == 1 {
			serveOneAndDrop(conn, uint32(n))
			return
		}
		serveLoop(conn, uint32(n))
	}))
	t.Cleanup(srv.Close)

	sock := mustDial(t, srv.URL)
	reconnected := make(chan string, 1)
	sock.SetOnSession(func(id string) {
		select {
		case reconnected <- id:
		default:
		}
	})

	res, err := sock.Call(context.Background(), wire.Write, wire.Params{})
	if err != nil || res.Written != 1 {
		t.Fatalf("first call: res=%+v err=%v", res, err)
	}
	waitSignal(t, reconnected, 5*time.Second, "reconnect after pre-hello drop")

	res, err = sock.Call(context.Background(), wire.Write, wire.Params{})
	if err != nil || res.Written != 3 {
		t.Fatalf("post-reconnect call: res=%+v err=%v", res, err)
	}
	if attempt.Load() < 3 {
		t.Fatalf("expected at least 3 attempts, got %d", attempt.Load())
	}
}

func TestCancelledCallDoesNotBreakSiblingCall(t *testing.T) {
	var conns atomic.Int32
	gotSibling := make(chan struct{}, 1)
	releaseSibling := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseSibling) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conns.Add(1)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		if err := greet(conn); err != nil {
			return
		}
		serveSiblingConn(conn, gotSibling, releaseSibling)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(release)

	sock := mustDial(t, srv.URL)
	sibRes := make(chan wire.Result, 1)
	sibErr := make(chan error, 1)
	go func() {
		res, err := sock.Call(context.Background(), wire.Read, wire.Params{})
		sibRes <- res
		sibErr <- err
	}()
	waitSignal(t, gotSibling, 5*time.Second, "sibling request")

	runCancelledBurst(sock, 16)
	release()

	if err := <-sibErr; err != nil {
		t.Fatalf("sibling call failed: %v", err)
	}
	if res := <-sibRes; res.Written != 42 {
		t.Fatalf("sibling written = %d, want 42", res.Written)
	}
	if conns.Load() != 1 {
		t.Fatalf("expected 1 websocket connection, got %d", conns.Load())
	}
}

func TestCloseDuringReconnectDialReturnsPromptly(t *testing.T) {
	var attempt atomic.Int32
	dialStarted := make(chan struct{}, 1)
	releaseDial := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempt.Add(1) > 1 {
			select {
			case dialStarted <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-releaseDial:
			}
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		if err := greet(conn); err != nil {
			return
		}
		serveOneAndDrop(conn, 1)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(releaseDial) })

	sock, err := Dial(context.Background(), srv.URL, "demo", "testtoken")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sock.Call(context.Background(), wire.Write, wire.Params{}); err != nil {
		t.Fatalf("first call: %v", err)
	}
	waitSignal(t, dialStarted, 5*time.Second, "reconnect dial start")

	closed := make(chan error, 1)
	go func() { closed <- sock.Close() }()
	waitSignal(t, closed, 2*time.Second, "Socket.Close during reconnect dial")
}

func TestReconnectRefusalStopsCleanly(t *testing.T) {
	var attempt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempt.Add(1) > 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"token expired"}}`))
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		if err := greet(conn); err != nil {
			return
		}
		serveOneAndDrop(conn, 1)
	}))
	t.Cleanup(srv.Close)

	sock := mustDial(t, srv.URL)
	if _, err := sock.Call(context.Background(), wire.Write, wire.Params{}); err != nil {
		t.Fatalf("first call: %v", err)
	}
	waitSignal(t, sock.Done(), 5*time.Second, "socket stop after refusal")

	assertRefusalErr(t, sock.Err())
	if _, callErr := sock.Call(context.Background(), wire.Write, wire.Params{}); !errors.Is(callErr, ErrRefused) {
		t.Fatalf("post-refusal Call err = %v, want ErrRefused", callErr)
	}
	if attempt.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempt.Load())
	}
}

func serveOneAndDrop(conn *websocket.Conn, written uint32) {
	req, err := readCall(conn)
	if err != nil {
		return
	}
	_ = writeReply(conn, req.ID, wire.Result{Written: written})
	_ = conn.Close(websocket.StatusGoingAway, "drop")
}

func serveLoop(conn *websocket.Conn, written uint32) {
	for {
		req, err := readCall(conn)
		if err != nil {
			return
		}
		if err := writeReply(conn, req.ID, wire.Result{Written: written}); err != nil {
			return
		}
	}
}

func serveSiblingConn(conn *websocket.Conn, gotSibling chan<- struct{}, release <-chan struct{}) {
	var wmu sync.Mutex
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		req, err := readCall(conn)
		if err != nil {
			return
		}
		if req.Method == wire.Read {
			wg.Add(1)
			go func(id uint64) {
				defer wg.Done()
				select {
				case gotSibling <- struct{}{}:
				default:
				}
				<-release
				wmu.Lock()
				_ = writeReply(conn, id, wire.Result{Written: 42})
				wmu.Unlock()
			}(req.ID)
			continue
		}
		wmu.Lock()
		err = writeReply(conn, req.ID, wire.Result{Written: 1})
		wmu.Unlock()
		if err != nil {
			return
		}
	}
}

func runCancelledBurst(sock *Socket, count int) {
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		if i%2 == 0 {
			go func() {
				defer wg.Done()
				callPreCancelled(sock)
			}()
			continue
		}
		go func() {
			defer wg.Done()
			callRaceCancel(sock)
		}()
	}
	wg.Wait()
}

func callPreCancelled(sock *Socket) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = sock.Call(ctx, wire.Write, wire.Params{})
}

func callRaceCancel(sock *Socket) {
	ctx, cancel := context.WithCancel(context.Background())
	go cancel()
	_, _ = sock.Call(ctx, wire.Write, wire.Params{})
	cancel()
}

func waitSignal[T any](t *testing.T, ch <-chan T, timeout time.Duration, label string) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", label)
	}
}

func waitErr(t *testing.T, ch <-chan error, timeout time.Duration, label string) error {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-ch:
		return err
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", label)
		return nil
	}
}

func assertRefusalErr(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrRefused) || !Refused(err) {
		t.Fatalf("expected refusal error, got %v", err)
	}
	var ref *RefusalError
	if !errors.As(err, &ref) {
		t.Fatalf("expected *RefusalError, got %T (%v)", err, err)
	}
}
