package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"fs-relay/internal/client"
	"fs-relay/internal/local"
	"fs-relay/internal/wire"
)

type testBackend struct {
	srv  *httptest.Server
	dir  string
	hits atomic.Int64
}

func startTestBackend(t *testing.T, token string, files map[string][]byte) *testBackend {
	t.Helper()
	root := t.TempDir()
	nsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(nsDir, 0o755); err != nil {
		t.Fatalf("mkdir ns: %v", err)
	}
	for name, content := range files {
		full := filepath.Join(nsDir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir parent: %v", err)
		}
		if err := os.WriteFile(full, content, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	tree := local.New(root)
	t.Cleanup(func() { _ = tree.Close() })
	h, raw := handler(tree, newHub(token))
	t.Cleanup(raw.closeAll)
	tb := &testBackend{dir: nsDir}
	tb.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tb.hits.Add(1)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(tb.srv.Close)
	return tb
}

func startTestRouter(t *testing.T, clientTok, backendTok string, urls ...string) (*router, *httptest.Server) {
	t.Helper()
	parsed, err := parseBackendURLs(urls)
	if err != nil {
		t.Fatalf("parseBackendURLs: %v", err)
	}
	rt := newRouter(routerConfig{
		backends:       parsed,
		clientToken:    clientTok,
		backendToken:   backendTok,
		healthCooldown: 5 * time.Second,
		backendTimeout: 5 * time.Second,
		halfFlowTTL:    5 * time.Second,
	})
	t.Cleanup(rt.raw.closeAll)
	srv := httptest.NewServer(rt.handler())
	t.Cleanup(srv.Close)
	return rt, srv
}

func assertHealthz(t *testing.T, baseURL string, want int) {
	t.Helper()
	resp, _ := doHTTPFS(t, http.MethodGet, baseURL+"/healthz", "", nil)
	if resp.StatusCode != want {
		t.Fatalf("GET /healthz = %d, want %d", resp.StatusCode, want)
	}
}

func assertWireEROFS(t *testing.T, label string, err error) {
	t.Helper()
	var we *wire.Error
	if !errors.As(err, &we) || wire.ErrnoFromWire(we.Code) != syscall.EROFS {
		t.Fatalf("%s err = %v, want wire EROFS", label, err)
	}
}

func TestRouterParseFlags(t *testing.T) {
	tokFile := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(tokFile, []byte("file-secret-123\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}
	cases := []struct {
		name    string
		args    []string
		wantErr bool
		wantCli string
		wantBck string
	}{
		{"missing backend", []string{"-token", "secret-1234"}, true, "", ""},
		{"invalid scheme", []string{"-backend", "ftp://node1:8080", "-token", "secret-1234"}, true, "", ""},
		{"query in backend", []string{"-backend", "http://node1:8080?x=1", "-token", "secret-1234"}, true, "", ""},
		{"empty query in backend", []string{"-backend", "http://node1:8080?", "-token", "secret-1234"}, true, "", ""},
		{"fragment in backend", []string{"-backend", "http://node1:8080#part", "-token", "secret-1234"}, true, "", ""},
		{"duplicate backend", []string{"-backend", "http://node1:8080/", "-backend", "http://node1:8080", "-token", "secret-1234"}, true, "", ""},
		{"missing tokens", []string{"-backend", "http://node1:8080"}, true, "", ""},
		{"conflicting client flags", []string{"-backend", "http://node1:8080", "-token", "secret-1234", "-token-file", tokFile}, true, "", ""},
		{"non-positive cooldown", []string{"-backend", "http://node1:8080", "-token", "secret-1234", "-health-cooldown", "0s"}, true, "", ""},
		{"shared token", []string{"-backend", "http://node1:8080", "-backend", "http://node2:8080", "-token", "shared-secret-1"}, false, "shared-secret-1", "shared-secret-1"},
		{"separate tokens", []string{"-backend", "http://node1:8080", "-token", "client-secret-1", "-backend-token-file", tokFile}, false, "client-secret-1", "file-secret-123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _, err := parseRouterFlags(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.clientToken != tc.wantCli || cfg.backendToken != tc.wantBck {
				t.Fatalf("tokens = (%q, %q), want (%q, %q)", cfg.clientToken, cfg.backendToken, tc.wantCli, tc.wantBck)
			}
		})
	}
}

func TestRouterHTTPDistributionAndFailover(t *testing.T) {
	const tok = "router-secret-1"
	files := map[string][]byte{"hello.txt": []byte("hello world")}
	b1 := startTestBackend(t, tok, files)
	b2 := startTestBackend(t, tok, files)
	rt, srv := startTestRouter(t, tok, tok, b1.srv.URL, b2.srv.URL)

	now := time.Unix(1000, 0)
	rt.pool.now = func() time.Time { return now }
	assertHealthz(t, srv.URL, http.StatusOK)

	for range 4 {
		resp, body := doHTTPFS(t, http.MethodGet, srv.URL+"/http/docs/hello.txt", tok, nil)
		if resp.StatusCode != http.StatusOK || string(body) != "hello world" {
			t.Fatalf("GET /http status=%d body=%q", resp.StatusCode, body)
		}
	}
	if b1.hits.Load() == 0 || b2.hits.Load() == 0 {
		t.Fatalf("expected hits on both backends, got b1=%d b2=%d", b1.hits.Load(), b2.hits.Load())
	}

	if resp, _ := doHTTPFS(t, http.MethodPut, srv.URL+"/http/docs/hello.txt", tok, nil); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("PUT status = %d, want 405", resp.StatusCode)
	}

	b1.srv.Close()
	for range 3 {
		resp, body := doHTTPFS(t, http.MethodGet, srv.URL+"/http/docs/hello.txt", tok, nil)
		if resp.StatusCode != http.StatusOK || string(body) != "hello world" {
			t.Fatalf("failover status=%d body=%q", resp.StatusCode, body)
		}
	}

	b2.srv.Close()
	if resp, _ := doHTTPFS(t, http.MethodGet, srv.URL+"/http/docs/hello.txt", tok, nil); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("all-down status = %d, want 502", resp.StatusCode)
	}
	assertHealthz(t, srv.URL, http.StatusServiceUnavailable)

	now = now.Add(6 * time.Second)
	assertHealthz(t, srv.URL, http.StatusOK)
}

func verifySocketRawRead(t *testing.T, ctx context.Context, baseURL, tok string, s *client.Socket, want []byte) {
	t.Helper()
	raw, err := client.DialRawWithClient(ctx, baseURL, "docs", tok, s.ID())
	if err != nil {
		t.Fatalf("DialRawWithClient: %v", err)
	}
	defer raw.Close()
	lu, err := s.Call(ctx, wire.Lookup, wire.Params{Inode: 1, Name: "big.bin"})
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	op, err := s.Call(ctx, wire.Open, wire.Params{Inode: lu.Attr.Ino, Flags: 0})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	buf := make([]byte, len(want))
	n, err := raw.ReadInto(ctx, lu.Attr.Ino, op.Fh, 0, buf)
	if err != nil || n != len(want) || !bytes.Equal(buf[:n], want) {
		t.Fatalf("raw.ReadInto err=%v n=%d", err, n)
	}
}

func TestRouterSameIPDistributionAndRawPairing(t *testing.T) {
	const tok = "router-secret-2"
	payload := bytes.Repeat([]byte("A"), 128*1024)
	files := map[string][]byte{"big.bin": payload}
	b1 := startTestBackend(t, tok, files)
	b2 := startTestBackend(t, tok, files)
	_, srv := startTestRouter(t, tok, tok, b1.srv.URL, b2.srv.URL)

	ctx := context.Background()
	s1, err := client.Dial(ctx, srv.URL, "docs", tok)
	if err != nil {
		t.Fatalf("Dial s1: %v", err)
	}
	defer s1.Close()
	s2, err := client.Dial(ctx, srv.URL, "docs", tok)
	if err != nil {
		t.Fatalf("Dial s2: %v", err)
	}
	defer s2.Close()

	if b1.hits.Load() == 0 || b2.hits.Load() == 0 {
		t.Fatalf("two mounts from same IP should hit both backends: b1=%d b2=%d", b1.hits.Load(), b2.hits.Load())
	}
	verifySocketRawRead(t, ctx, srv.URL, tok, s1, payload)
	verifySocketRawRead(t, ctx, srv.URL, tok, s2, payload)
}

func TestRouterHalfFlowBudgetAndExpiry(t *testing.T) {
	const tok = "router-secret-3"
	files := map[string][]byte{"a.txt": []byte("alpha")}
	b1 := startTestBackend(t, tok, files)
	b2 := startTestBackend(t, tok, files)
	rt, srv := startTestRouter(t, tok, tok, b1.srv.URL, b2.srv.URL)

	now := time.Unix(2000, 0)
	rt.pool.now = func() time.Time { return now }
	rt.pool.maxHalfFlows = 2

	ctx := context.Background()
	s1, err := client.Dial(ctx, srv.URL, "docs", tok)
	if err != nil {
		t.Fatalf("Dial s1: %v", err)
	}
	defer s1.Close()
	s2, err := client.Dial(ctx, srv.URL, "docs", tok)
	if err != nil {
		t.Fatalf("Dial s2: %v", err)
	}
	defer s2.Close()

	if _, err := client.Dial(ctx, srv.URL, "docs", tok); err == nil {
		t.Fatalf("expected 429 error on 3rd half-flow")
	}

	raw1, err := client.DialRawWithClient(ctx, srv.URL, "docs", tok, s1.ID())
	if err != nil {
		t.Fatalf("DialRawWithClient s1: %v", err)
	}
	defer raw1.Close()

	s3, err := client.Dial(ctx, srv.URL, "docs", tok)
	if err != nil {
		t.Fatalf("Dial s3 after completing s1: %v", err)
	}
	defer s3.Close()

	if _, err := client.DialRaw(ctx, srv.URL, "docs", tok); err == nil {
		t.Fatalf("expected 501 on /raw without Fsr-Client")
	}
	if _, err := client.DialRawWithClient(ctx, srv.URL, "docs", tok, "forged.sig"); err == nil {
		t.Fatalf("expected 400 on forged Fsr-Client")
	}

	now = now.Add(6 * time.Second)
	if _, err := client.DialRawWithClient(ctx, srv.URL, "docs", tok, s2.ID()); err == nil {
		t.Fatalf("expected 409 on expired half-flow")
	}
}

type deniedCase struct {
	name   string
	method string
	params wire.Params
}

func deniedMutationCases() []deniedCase {
	return []deniedCase{
		{"write", wire.Write, wire.Params{Inode: 1, Fh: 1, Data: []byte("x")}},
		{"create", wire.Create, wire.Params{Inode: 1, Name: "new.txt", Mode: 0o644}},
		{"mkdir", wire.Mkdir, wire.Params{Inode: 1, Name: "dir", Mode: 0o755}},
		{"rmdir", wire.Rmdir, wire.Params{Inode: 1, Name: "dir"}},
		{"unlink", wire.Unlink, wire.Params{Inode: 1, Name: "file.txt"}},
		{"rename", wire.Rename, wire.Params{Inode: 1, Name: "file.txt", NewInode: 1, NewName: "b.txt"}},
		{"symlink", wire.Symlink, wire.Params{Inode: 1, Name: "ln", Target: "file.txt"}},
		{"setattr", wire.Setattr, wire.Params{Inode: 1, Valid: wire.SetSize, Size: 0}},
		{"copyfilerange", wire.CopyFileRange, wire.Params{Inode: 1, Fh: 1, FhOut: 1, Size: 1}},
		{"setlk", wire.Setlk, wire.Params{Inode: 1, Owner: 1, Lock: wire.LockWrite}},
		{"setlkw", wire.Setlkw, wire.Params{Inode: 1, Owner: 1, Lock: wire.LockWrite}},
		{"fsync", wire.Fsync, wire.Params{Inode: 1, Fh: 1}},
		{"unknown", "fallocate", wire.Params{Inode: 1}},
		{"open_wronly", wire.Open, wire.Params{Inode: 1, Flags: 1}},
		{"open_rdwr", wire.Open, wire.Params{Inode: 1, Flags: 2}},
		{"open_creat", wire.Open, wire.Params{Inode: 1, Flags: wire.OpenCreate}},
		{"open_trunc", wire.Open, wire.Params{Inode: 1, Flags: wire.OpenTrunc}},
		{"open_append", wire.Open, wire.Params{Inode: 1, Flags: wire.OpenAppend}},
		{"access_wok", wire.Access, wire.Params{Inode: 1, Mask: wireAccessWriteOK}},
	}
}

func assertBackendsUnmodified(t *testing.T, dirs []string, content []byte) {
	t.Helper()
	for i, dir := range dirs {
		got, err := os.ReadFile(filepath.Join(dir, "file.txt"))
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("backend %d mutated: err=%v data=%q", i, err, got)
		}
		if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
			t.Fatalf("backend %d has unexpected new.txt", i)
		}
	}
}

func TestRouterReadOnlyEnforcement(t *testing.T) {
	const tok = "router-secret-4"
	content := []byte("immutable-data")
	b1 := startTestBackend(t, tok, map[string][]byte{"file.txt": content})
	b2 := startTestBackend(t, tok, map[string][]byte{"file.txt": content})
	_, srv := startTestRouter(t, tok, tok, b1.srv.URL, b2.srv.URL)

	ctx := context.Background()
	denied := deniedMutationCases()
	pc := &client.Client{URL: srv.URL, NS: "docs", Token: tok}
	for _, tc := range denied {
		t.Run("post_"+tc.name, func(t *testing.T) {
			_, err := pc.Call(ctx, tc.method, tc.params)
			assertWireEROFS(t, "POST "+tc.name, err)
		})
	}

	sock, err := client.Dial(ctx, srv.URL, "docs", tok)
	if err != nil {
		t.Fatalf("Dial WS: %v", err)
	}
	defer sock.Close()
	for _, tc := range denied {
		t.Run("ws_"+tc.name, func(t *testing.T) {
			_, err := sock.Call(ctx, tc.method, tc.params)
			assertWireEROFS(t, "WS "+tc.name, err)
		})
	}

	lu, err := sock.Call(ctx, wire.Lookup, wire.Params{Inode: 1, Name: "file.txt"})
	if err != nil {
		t.Fatalf("WS lookup after EROFS: %v", err)
	}
	op, err := sock.Call(ctx, wire.Open, wire.Params{Inode: lu.Attr.Ino, Flags: 0})
	if err != nil {
		t.Fatalf("WS open after EROFS: %v", err)
	}
	rd, err := sock.Call(ctx, wire.Read, wire.Params{Inode: lu.Attr.Ino, Fh: op.Fh, Size: uint64(len(content))})
	if err != nil || !bytes.Equal(rd.Data, content) {
		t.Fatalf("WS read after EROFS: err=%v data=%q", err, rd.Data)
	}

	raw, err := client.DialRawWithClient(ctx, srv.URL, "docs", tok, sock.ID())
	if err != nil {
		t.Fatalf("DialRawWithClient: %v", err)
	}
	defer raw.Close()
	_, err = raw.Write(ctx, op.Fh, 0, []byte("mutated!"))
	assertWireEROFS(t, "RawWrite", err)
	buf := make([]byte, len(content))
	n, err := raw.ReadInto(ctx, lu.Attr.Ino, op.Fh, 0, buf)
	if err != nil || !bytes.Equal(buf[:n], content) {
		t.Fatalf("RawRead after RawWrite EROFS: err=%v data=%q", err, buf[:n])
	}
	assertBackendsUnmodified(t, []string{b1.dir, b2.dir}, content)
}

func TestRouterSeparateBackendToken(t *testing.T) {
	const cliTok = "client-only-secret"
	const bckTok = "backend-only-secret"
	b1 := startTestBackend(t, bckTok, map[string][]byte{"note.txt": []byte("ok")})
	_, srv := startTestRouter(t, cliTok, bckTok, b1.srv.URL)

	if resp, _ := doHTTPFS(t, http.MethodGet, srv.URL+"/http/docs/note.txt", bckTok, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", resp.StatusCode)
	}
	resp, body := doHTTPFS(t, http.MethodGet, srv.URL+"/http/docs/note.txt", cliTok, nil)
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("client token status=%d body=%q", resp.StatusCode, body)
	}
	u, _ := url.Parse("https://example.com")
	if got := dialHostPort(u); got != "example.com:443" {
		t.Fatalf("dialHostPort = %q, want example.com:443", got)
	}
}

func TestRouterClientCancelDoesNotMarkBackendDown(t *testing.T) {
	const tok = "router-secret-5"
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	t.Cleanup(func() { close(release); slow.Close() })

	_, srv := startTestRouter(t, tok, tok, slow.URL)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/http/docs/a.txt", nil)
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+tok)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
	}
	assertHealthz(t, srv.URL, http.StatusOK)
}

func TestRouterPoolReservationExpiryAndJoinAffinity(t *testing.T) {
	urls, _ := parseBackendURLs([]string{"http://node1:8080", "http://node2:8080"})
	pool := newRouterPool(urls, 5*time.Second, 5*time.Second)
	pool.maxHalfFlows = 1
	now := time.Unix(3000, 0)
	pool.now = func() time.Time { return now }

	// Unbound reservation expires after halfTTL and rejects late binding.
	resID, err := pool.reserveHalfFlow("10.0.0.1")
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if _, err := pool.reserveHalfFlow("10.0.0.1"); !errors.Is(err, errTooManyHalfFlows) {
		t.Fatalf("expected 429 while reservation pending, got %v", err)
	}
	now = now.Add(6 * time.Second)
	if _, ok := pool.bindHalfFlow(resID, "cid.sig", "10.0.0.1", pool.backends[0]); ok {
		t.Fatalf("expected late bind after reservation expiry to fail")
	}

	// Open stream keeps POST affinity past halfTTL even without /raw attach.
	resID, err = pool.reserveHalfFlow("10.0.0.1")
	if err != nil {
		t.Fatalf("reserve after expiry: %v", err)
	}
	gen1, ok := pool.bindHalfFlow(resID, "cid.sig", "10.0.0.1", pool.backends[0])
	if !ok {
		t.Fatalf("bindHalfFlow failed")
	}
	now = now.Add(6 * time.Second)
	if got := pool.pickForClient("cid.sig"); got != pool.backends[0] {
		t.Fatalf("POST affinity lost while join stream open: got %v", got)
	}
	// Late /raw attach after halfTTL is still rejected.
	if _, ok := pool.matchFlow("cid.sig"); ok {
		t.Fatalf("expected expired /raw attach to fail")
	}
	// Replacement stream takes ownership only on activateReconnect; closing the stale one does not clear it.
	gen2 := mustActivateReconnect(t, pool, "cid.sig", pool.backends[0])
	if gen2 == gen1 {
		t.Fatalf("expected new generation, got %d", gen2)
	}
	pool.closeFlow("cid.sig", 0, gen1)
	now = now.Add(6 * time.Second)
	if got := pool.pickForClient("cid.sig"); got != pool.backends[0] {
		t.Fatalf("stale close cleared replacement stream: got %v", got)
	}
	// Closing active stream starts short grace window; after grace it is purged.
	pool.closeFlow("cid.sig", 0, gen2)
	gen3 := mustActivateReconnect(t, pool, "cid.sig", pool.backends[0])
	pool.closeFlow("cid.sig", 0, gen3)
	now = now.Add(6 * time.Second)
	if _, exists, _ := pool.lookupReconnect("cid.sig"); exists {
		t.Fatalf("expected reconnect after grace window to fail")
	}
}

func mustActivateReconnect(t *testing.T, pool *routerPool, cid string, want *routerBackend) uint64 {
	t.Helper()
	b, exists, healthy := pool.lookupReconnect(cid)
	if !exists || !healthy || b != want {
		t.Fatalf("lookupReconnect(%q): b=%v exists=%v healthy=%v", cid, b, exists, healthy)
	}
	gen, ok := pool.activateReconnect(cid)
	if !ok {
		t.Fatalf("activateReconnect(%q) failed", cid)
	}
	return gen
}

func TestRouterOversizedRawRequestClosesConn(t *testing.T) {
	const tok = "router-secret-6"
	files := map[string][]byte{"f.txt": []byte("hello")}
	b1 := startTestBackend(t, tok, files)
	_, srv := startTestRouter(t, tok, tok, b1.srv.URL)

	ctx := context.Background()
	sock, err := client.Dial(ctx, srv.URL, "docs", tok)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sock.Close()
	raw, err := client.DialRawWithClient(ctx, srv.URL, "docs", tok, sock.ID())
	if err != nil {
		t.Fatalf("DialRawWithClient: %v", err)
	}
	defer raw.Close()

	oversized := make([]byte, raw.Max()+1)
	if _, err := raw.Write(ctx, 1, 0, oversized); err == nil {
		t.Fatalf("expected oversized RawWrite to fail")
	} else {
		var we *wire.Error
		if errors.As(err, &we) {
			t.Fatalf("expected connection close on oversized raw request, got wire error %v", we)
		}
	}
}
