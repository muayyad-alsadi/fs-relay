package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"fs-relay/internal/client"
	"fs-relay/internal/local"
	"fs-relay/internal/wire"

	"github.com/coder/websocket"
)

func TestAudit66ReadOnlyRefusesReleaseWithData(t *testing.T) {
	cases := []struct {
		name   string
		method string
		data   []byte
		want   bool
	}{
		{name: "release empty", method: wire.Release, want: true},
		{name: "release data", method: wire.Release, data: []byte("x"), want: false},
		{name: "releasedir empty", method: wire.Releasedir, want: true},
		{name: "releasedir data", method: wire.Releasedir, data: []byte("x"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := wire.Request{Method: tc.method, Params: wire.Params{Data: tc.data}}
			if got := allowReadOnly(req); got != tc.want {
				t.Fatalf("allowReadOnly(%s, len=%d) = %v, want %v", tc.method, len(tc.data), got, tc.want)
			}
		})
	}
	b := startTestBackend(t, "backend-tok", map[string][]byte{"note.txt": []byte("orig")})
	_, srv := startTestRouter(t, "client-tok", "backend-tok", b.srv.URL)
	body, err := wire.MarshalRequest(wire.Release, wire.Params{Namespace: "docs", Fh: 1, Data: []byte("bad")})
	if err != nil {
		t.Fatal(err)
	}
	resp, raw := postRouterFS(t, srv.URL+"/fs/docs", "client-tok", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, raw)
	}
	_, err = wire.DecodeResponse(raw)
	var werr *wire.Error
	if !errors.As(err, &werr) || werr.Code != wire.ErrnoToWire(syscall.EROFS) {
		t.Fatalf("got err %v, want EROFS", err)
	}
}

func TestAudit67RouterPostJoinReconnectsSameBackend(t *testing.T) {
	b1 := startTestBackend(t, "backend-tok", map[string][]byte{"a.txt": []byte("one")})
	b2 := startTestBackend(t, "backend-tok", map[string][]byte{"a.txt": []byte("two")})
	_, srv := startTestRouter(t, "client-tok", "backend-tok", b1.srv.URL, b2.srv.URL)

	cid, cancel1 := openRouterJoin(t, srv.URL+"/fs/docs", "client-tok", "")
	firstTarget := b1
	other := b2
	if b2.hits.Load() > 0 {
		firstTarget, other = b2, b1
	}
	if firstTarget.hits.Load() != 1 || other.hits.Load() != 0 {
		t.Fatalf("initial hits b1=%d b2=%d", b1.hits.Load(), b2.hits.Load())
	}
	cancel1()

	cid2, cancel2 := openRouterJoin(t, srv.URL+"/fs/docs", "client-tok", cid)
	defer cancel2()
	if cid2 != cid {
		t.Fatalf("rejoined cid %q, want %q", cid2, cid)
	}
	if firstTarget.hits.Load() != 2 || other.hits.Load() != 0 {
		t.Fatalf("after rejoin hits target=%d other=%d", firstTarget.hits.Load(), other.hits.Load())
	}
}

func openRouterJoin(t *testing.T, target, token, clientID string) (string, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	body, err := wire.MarshalRequest(wire.Join, wire.Params{Namespace: "docs", Client: clientID})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", wire.ContentType)
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		t.Fatalf("join status %d: %s", resp.StatusCode, b)
	}
	frame, err := wire.ReadFrame(resp.Body)
	if err != nil {
		resp.Body.Close()
		cancel()
		t.Fatal(err)
	}
	pub, err := wire.DecodePub(frame)
	if err != nil || pub.Client == "" {
		resp.Body.Close()
		cancel()
		t.Fatalf("decode hello: %+v %v", pub, err)
	}
	return pub.Client, func() {
		cancel()
		resp.Body.Close()
	}
}

func TestAudit75ForgedWSClientRejectedAndLogged(t *testing.T) {
	logs := captureLog(t)
	handler := newHandler(newTestTree(t), testToken)

	wsReq := httptest.NewRequest(http.MethodGet, "/ws/demo?client=forged-id.bad-sig", nil)
	wsReq.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+testToken)
	wsRec := httptest.NewRecorder()
	handler.ServeHTTP(wsRec, wsReq)
	if wsRec.Code != http.StatusBadRequest || !strings.Contains(wsRec.Body.String(), "bad client") {
		t.Fatalf("ws forged status=%d body=%q", wsRec.Code, wsRec.Body.String())
	}
	if !strings.Contains(logs.String(), "bad client") {
		t.Fatalf("expected bad client log, got %q", logs.String())
	}

	logs.Reset()
	postBody, err := wire.MarshalRequest(wire.Getlk, wire.Params{Namespace: "demo", Inode: 1, Client: "forged-id.bad-sig"})
	if err != nil {
		t.Fatal(err)
	}
	postReq := httptest.NewRequest(http.MethodPost, "/fs/demo", bytes.NewReader(postBody))
	postReq.Header.Set("Content-Type", wire.ContentType)
	postReq.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+testToken)
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusBadRequest || !strings.Contains(postRec.Body.String(), "bad client") {
		t.Fatalf("post forged status=%d body=%q", postRec.Code, postRec.Body.String())
	}
	if !strings.Contains(logs.String(), "bad client") {
		t.Fatalf("expected post bad client log, got %q", logs.String())
	}
}

func TestAudit76HTTPServerHasIdleTimeout(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler())
	if srv.IdleTimeout <= 0 {
		t.Fatalf("IdleTimeout = %v, want > 0", srv.IdleTimeout)
	}
	if srv.ReadHeaderTimeout <= 0 {
		t.Fatalf("ReadHeaderTimeout = %v, want > 0", srv.ReadHeaderTimeout)
	}
}

func TestAudit77RouterWSErrorHidesBackendAddress(t *testing.T) {
	logs := captureLog(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := ln.Addr().String()
	_ = ln.Close()

	_, srv := startTestRouter(t, "client-tok", "backend-tok", "http://"+deadAddr)
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/ws/docs", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" client-tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d body=%q, want 502", resp.StatusCode, body)
	}
	if strings.Contains(string(body), deadAddr) || strings.TrimSpace(string(body)) != "backend unavailable" {
		t.Fatalf("unexpected body %q (deadAddr=%s)", body, deadAddr)
	}
	if !strings.Contains(logs.String(), deadAddr) {
		t.Fatalf("expected backend detail in log, got %q", logs.String())
	}
}

func TestAudit78ReleaseWithFhOnlySendsEviction(t *testing.T) {
	tree, dir := newTestTreeDir(t)
	if err := os.WriteFile(filepath.Join(dir, "demo", "a.txt"), []byte("init"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHub(testToken)
	httpHandler, raw := handler(tree, h)
	t.Cleanup(raw.closeAll)
	srv := httptest.NewServer(httpHandler)
	t.Cleanup(srv.Close)

	m, err := h.attach("demo", "", false, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.detach("demo", m) })

	fh := openTestFileFH(t, tree, "a.txt")
	body, err := wire.MarshalRequest(wire.Release, wire.Params{
		Namespace: "demo",
		Fh:        fh,
		Data:      []byte("post-updated"),
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, rawRep := postRouterFS(t, srv.URL+"/fs/demo", testToken, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("release status=%d body=%q", resp.StatusCode, rawRep)
	}
	if ev := awaitEvict(t, m.ch); ev.Name != "a.txt" {
		t.Fatalf("evict name = %q, want a.txt", ev.Name)
	}

	fh2 := openTestFileFH(t, tree, "a.txt")
	sendWSRelease(t, srv.URL, fh2, []byte("ws-updated"))
	if ev := awaitEvict(t, m.ch); ev.Name != "a.txt" {
		t.Fatalf("evict name = %q, want a.txt", ev.Name)
	}
}

func openTestFileFH(t *testing.T, tree *local.Tree, name string) uint64 {
	t.Helper()
	ctx := context.Background()
	lr, err := tree.Call(ctx, wire.Lookup, wire.Params{Namespace: "demo", Inode: 1, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	or, err := tree.Call(ctx, wire.Open, wire.Params{Namespace: "demo", Inode: lr.Attr.Ino, Flags: wire.OpenToWire(syscall.O_WRONLY)})
	if err != nil {
		t.Fatal(err)
	}
	return or.Fh
}

func sendWSRelease(t *testing.T, baseURL string, fh uint64, data []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + "/ws/demo"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{wire.TokenHeader: {wire.TokenScheme + " " + testToken}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatal(err)
	}
	msg, err := wire.MarshalCall(1, wire.Release, wire.Params{Namespace: "demo", Fh: fh, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, msg); err != nil {
		t.Fatal(err)
	}
	for {
		_, repBytes, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rp, err := wire.DecodeReply(repBytes)
		if err != nil {
			t.Fatal(err)
		}
		if rp.ID == 1 {
			if rp.Err != nil {
				t.Fatalf("ws release err: %v", rp.Err)
			}
			return
		}
	}
}

func TestAudit81UUIDv7PreservesRandomBits(t *testing.T) {
	seen := map[string]struct{}{}
	for range 64 {
		id, err := newID()
		if err != nil {
			t.Fatal(err)
		}
		if !validID(id) {
			t.Fatalf("invalid id %q", id)
		}
		if id[14] != '7' {
			t.Fatalf("expected version 7 in %q", id)
		}
		if !strings.ContainsRune("89ab", rune(id[19])) {
			t.Fatalf("expected RFC 4122 variant in %q", id)
		}
		seen[id[15:18]] = struct{}{}
	}
	if len(seen) < 2 {
		t.Fatalf("rand_a bits appear fixed: %v", seen)
	}
	tok, err := newToken()
	if err != nil || len(tok) != 64 || wire.CheckToken(tok) != nil {
		t.Fatalf("newToken() = %q, %v", tok, err)
	}
}

func TestRouterFlowLifecycleSeam(t *testing.T) {
	b1 := startTestBackend(t, "backend-tok", nil)
	b2 := startTestBackend(t, "backend-tok", nil)
	rt, _ := startTestRouter(t, "client-tok", "backend-tok", b1.srv.URL, b2.srv.URL)

	flow, code, err := rt.openFlow("127.0.0.1", "")
	if err != nil || code != 0 || flow.resID == 0 {
		t.Fatalf("openFlow: flow=%+v code=%d err=%v", flow, code, err)
	}
	cid := signClient("backend-tok", "01234567-89ab-7def-8123-456789abcdef")
	if !flow.bind(cid) || flow.resID != 0 || flow.signedID != cid {
		t.Fatalf("bind failed: %+v", flow)
	}
	origBackend := flow.backend
	flow.Close()
	flow.Close() // idempotent

	// Rejected reconnect (closed before activate) leaves the binding intact.
	unactivated, code, err := rt.openFlow("127.0.0.1", cid)
	if err != nil || code != 0 || !unactivated.rejoin || unactivated.backend != origBackend {
		t.Fatalf("unactivated openFlow: flow=%+v code=%d err=%v", unactivated, code, err)
	}
	unactivated.Close()

	rejoined, code, err := rt.openFlow("127.0.0.1", cid)
	if err != nil || code != 0 || rejoined.resID != 0 || rejoined.backend != origBackend || !rejoined.activate() {
		t.Fatalf("reconnect failed: flow=%+v code=%d err=%v", rejoined, code, err)
	}

	// Temporary cooldown on an active binding returns 503 (retryable).
	rt.pool.markDown(origBackend)
	if _, code, err := rt.openFlow("127.0.0.1", cid); code != http.StatusServiceUnavailable || err == nil {
		t.Fatalf("cooldown reconnect: code=%d err=%v, want 503", code, err)
	}
	rejoined.Close()

	// Permanent binding loss (unknown/pruned cid) on multi-backend returns 410 Gone (terminal).
	staleCID := signClient("backend-tok", "01234567-89ab-7def-8123-456789abcde0")
	if _, code, err := rt.openFlow("127.0.0.1", staleCID); code != http.StatusGone || err == nil {
		t.Fatalf("expired binding reconnect: code=%d err=%v, want 410", code, err)
	}
}

func TestRouterWSAndRawProxySeams(t *testing.T) {
	b1 := startTestBackend(t, "backend-tok", map[string][]byte{"note.txt": []byte("hello-raw-proxy")})
	_, rsrv := startTestRouter(t, "client-tok", "backend-tok", b1.srv.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Exercise serveWS -> bridgeWS -> pumpWSClient (allowed Lookup + refused Write).
	wsURL := "ws" + strings.TrimPrefix(rsrv.URL, "http") + "/ws/docs"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{wire.TokenHeader: {wire.TokenScheme + " client-tok"}},
	})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	_, helloBytes, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read hello: %v", err)
	}
	hello, err := wire.DecodePub(helloBytes)
	if err != nil || hello.Client == "" {
		t.Fatalf("decode hello: %+v, %v", hello, err)
	}

	// Lookup note.txt via WS proxy.
	lookupMsg, err := wire.MarshalCall(1, wire.Lookup, wire.Params{Namespace: "docs", Inode: 1, Name: "note.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, lookupMsg); err != nil {
		t.Fatal(err)
	}
	_, repBytes, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := wire.DecodeReply(repBytes)
	if err != nil || rep.Err != nil || rep.Result.Attr == nil {
		t.Fatalf("lookup reply: %+v, %v", rep, err)
	}

	// Write must be refused with EROFS by pumpWSClient.
	writeMsg, err := wire.MarshalCall(2, wire.Write, wire.Params{Namespace: "docs", Inode: rep.Result.Attr.Ino, Data: []byte("nope")})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, writeMsg); err != nil {
		t.Fatal(err)
	}
	_, rep2Bytes, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rep2, err := wire.DecodeReply(rep2Bytes)
	if err != nil || rep2.Err == nil || wire.ErrnoFromWire(rep2.Err.Code) != syscall.EROFS {
		t.Fatalf("write reply: %+v, %v, want EROFS", rep2, err)
	}

	// Open note.txt read-only via WS proxy, then exercise serveRaw -> proxyRawLoop -> forwardRawRead.
	openMsg, err := wire.MarshalCall(3, wire.Open, wire.Params{Namespace: "docs", Inode: rep.Result.Attr.Ino, Flags: wire.OpenToWire(syscall.O_RDONLY)})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, openMsg); err != nil {
		t.Fatal(err)
	}
	_, rep3Bytes, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rep3, err := wire.DecodeReply(rep3Bytes)
	if err != nil || rep3.Err != nil || rep3.Result.Fh == 0 {
		t.Fatalf("open reply: %+v, %v", rep3, err)
	}

	raw, err := client.DialRawWithClient(ctx, rsrv.URL, "docs", "client-tok", hello.Client)
	if err != nil {
		t.Fatalf("DialRawWithClient: %v", err)
	}
	defer raw.Close()
	buf := make([]byte, 32)
	n, err := raw.ReadInto(ctx, rep.Result.Attr.Ino, rep3.Result.Fh, 0, buf)
	if err != nil {
		t.Fatalf("raw.Read through router: %v", err)
	}
	if string(buf[:n]) != "hello-raw-proxy" {
		t.Fatalf("raw.Read = %q, want %q", buf[:n], "hello-raw-proxy")
	}
}

func postRouterFS(t *testing.T, target, token string, body []byte) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = http.Header{
		"Content-Type":   {wire.ContentType},
		wire.TokenHeader: {wire.TokenScheme + " " + token},
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, raw
}
