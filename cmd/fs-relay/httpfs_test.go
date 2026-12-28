package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fs-relay/internal/local"
)

func newHTTPFSTestServer(t *testing.T) (*httptest.Server, []byte, string) {
	t.Helper()
	root := t.TempDir()
	nsDir := filepath.Join(root, "demo")
	if err := os.MkdirAll(filepath.Join(nsDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	if err := os.WriteFile(filepath.Join(nsDir, "file.parquet"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../secret.txt", filepath.Join(nsDir, "escape.parquet")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file.parquet", filepath.Join(nsDir, "alias.parquet")); err != nil {
		t.Fatal(err)
	}
	tree := local.New(root)
	t.Cleanup(func() { _ = tree.Close() })
	const tok = "httpfs-test-token"
	srv := httptest.NewServer(newHandler(tree, tok))
	t.Cleanup(srv.Close)
	return srv, payload, tok
}

func doHTTPFS(t *testing.T, method, url, tok string, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return doRequest(t, req)
}

func doRequest(t *testing.T, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func TestHTTPFSHeadAndRanges(t *testing.T) {
	srv, payload, tok := newHTTPFSTestServer(t)
	fileURL := srv.URL + "/http/demo/file.parquet"

	headResp, headBody := doHTTPFS(t, http.MethodHead, fileURL, tok, nil)
	if headResp.StatusCode != http.StatusOK || len(headBody) != 0 {
		t.Fatalf("HEAD status=%d len=%d, want 200 empty", headResp.StatusCode, len(headBody))
	}
	if headResp.Header.Get("Accept-Ranges") != "bytes" || headResp.Header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("unexpected headers: Accept-Ranges=%q Cache-Control=%q", headResp.Header.Get("Accept-Ranges"), headResp.Header.Get("Cache-Control"))
	}

	rangeResp, rangeBody := doHTTPFS(t, http.MethodGet, fileURL, tok, map[string]string{"Range": "bytes=100-199"})
	if rangeResp.StatusCode != http.StatusPartialContent || rangeResp.Header.Get("Content-Range") != "bytes 100-199/1024" {
		t.Fatalf("single range status=%d content-range=%q", rangeResp.StatusCode, rangeResp.Header.Get("Content-Range"))
	}
	if !bytes.Equal(rangeBody, payload[100:200]) {
		t.Fatal("single range bytes mismatch")
	}

	multiResp, multiBody := doHTTPFS(t, http.MethodGet, fileURL, tok, map[string]string{"Range": "bytes=0-15, 500-515"})
	if multiResp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(multiResp.Header.Get("Content-Type"), "multipart/byteranges;") {
		t.Fatalf("multi range status=%d ct=%q", multiResp.StatusCode, multiResp.Header.Get("Content-Type"))
	}
	if !bytes.Contains(multiBody, payload[0:16]) || !bytes.Contains(multiBody, payload[500:516]) {
		t.Fatal("multi range body missing expected slices")
	}

	oobResp, _ := doHTTPFS(t, http.MethodGet, fileURL, tok, map[string]string{"Range": "bytes=2000-2099"})
	if oobResp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("OOB range status = %d, want 416", oobResp.StatusCode)
	}
}

func TestHTTPFSConditionalAndSymlink(t *testing.T) {
	srv, payload, tok := newHTTPFSTestServer(t)
	fileURL := srv.URL + "/http/demo/file.parquet"

	headResp, _ := doHTTPFS(t, http.MethodHead, fileURL, tok, nil)
	etag := headResp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag header")
	}

	notModResp, notModBody := doHTTPFS(t, http.MethodGet, fileURL, tok, map[string]string{"If-None-Match": etag})
	if notModResp.StatusCode != http.StatusNotModified || len(notModBody) != 0 {
		t.Fatalf("If-None-Match status=%d len=%d, want 304 empty", notModResp.StatusCode, len(notModBody))
	}

	staleResp, staleBody := doHTTPFS(t, http.MethodGet, fileURL, tok, map[string]string{"Range": "bytes=0-9", "If-Range": `"stale-etag"`})
	if staleResp.StatusCode != http.StatusOK || !bytes.Equal(staleBody, payload) {
		t.Fatalf("stale If-Range status=%d len=%d, want 200 full body", staleResp.StatusCode, len(staleBody))
	}

	aliasResp, aliasBody := doHTTPFS(t, http.MethodGet, srv.URL+"/http/demo/alias.parquet", tok, nil)
	if aliasResp.StatusCode != http.StatusOK || !bytes.Equal(aliasBody, payload) {
		t.Fatalf("in-namespace symlink status=%d len=%d, want 200 full body", aliasResp.StatusCode, len(aliasBody))
	}
}

func TestHTTPFSETagChangesOnSameSizeMtimeRestore(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "demo", "same.bin")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("ABCD"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	tree := local.New(root)
	t.Cleanup(func() { _ = tree.Close() })
	const tok = "etag-test-token"
	srv := httptest.NewServer(newHandler(tree, tok))
	t.Cleanup(srv.Close)

	u := srv.URL + "/http/demo/same.bin"
	r1, b1 := doHTTPFS(t, http.MethodGet, u, tok, nil)
	if r1.StatusCode != http.StatusOK || string(b1) != "ABCD" {
		t.Fatalf("first GET status=%d body=%q", r1.StatusCode, b1)
	}
	etag1 := r1.Header.Get("ETag")

	if err := os.WriteFile(p, []byte("WXYZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, orig.ModTime(), orig.ModTime()); err != nil {
		t.Fatal(err)
	}
	r2, b2 := doHTTPFS(t, http.MethodGet, u, tok, map[string]string{"If-None-Match": etag1})
	if r2.StatusCode != http.StatusOK || string(b2) != "WXYZ" {
		t.Fatalf("after rewrite+chtimes status=%d body=%q, want 200 WXYZ", r2.StatusCode, b2)
	}
	if r2.Header.Get("ETag") == etag1 {
		t.Fatalf("ETag did not change after same-size rewrite with restored mtime: %q", etag1)
	}
}

func TestHTTPFSErrorsAndAuth(t *testing.T) {
	srv, _, tok := newHTTPFSTestServer(t)
	cases := []struct {
		name   string
		method string
		path   string
		tok    string
		want   int
	}{
		{name: "missing token", method: http.MethodGet, path: "/http/demo/file.parquet", tok: "", want: http.StatusUnauthorized},
		{name: "wrong token", method: http.MethodGet, path: "/http/demo/file.parquet", tok: "wrong-token", want: http.StatusUnauthorized},
		{name: "missing namespace", method: http.MethodGet, path: "/http/ghost/file.parquet", tok: tok, want: http.StatusNotFound},
		{name: "empty file path", method: http.MethodGet, path: "/http/demo/", tok: tok, want: http.StatusBadRequest},
		{name: "directory target", method: http.MethodGet, path: "/http/demo/sub", tok: tok, want: http.StatusNotFound},
		{name: "missing file", method: http.MethodGet, path: "/http/demo/none.parquet", tok: tok, want: http.StatusNotFound},
		{name: "symlink escape", method: http.MethodGet, path: "/http/demo/escape.parquet", tok: tok, want: http.StatusBadRequest},
		{name: "encoded traversal", method: http.MethodGet, path: "/http/demo/%2e%2e/secret.txt", tok: tok, want: http.StatusBadRequest},
		{name: "method not allowed", method: http.MethodPost, path: "/http/demo/file.parquet", tok: tok, want: http.StatusMethodNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := doHTTPFS(t, tc.method, srv.URL+tc.path, tc.tok, nil)
			if resp.StatusCode != tc.want {
				t.Fatalf("%s %s status = %d, want %d (body=%q)", tc.method, tc.path, resp.StatusCode, tc.want, body)
			}
			if bytes.Contains(body, []byte("top-secret")) {
				t.Fatalf("leaked secret bytes on %s", tc.path)
			}
		})
	}
}

func BenchmarkHTTPFSRange(b *testing.B) {
	root := b.TempDir()
	nsDir := filepath.Join(root, "demo")
	if err := os.MkdirAll(nsDir, 0o755); err != nil {
		b.Fatal(err)
	}
	data := bytes.Repeat([]byte("fs-relay-parquet"), 256*1024) // 4 MiB
	if err := os.WriteFile(filepath.Join(nsDir, "bench.parquet"), data, 0o644); err != nil {
		b.Fatal(err)
	}
	tree := local.New(root)
	b.Cleanup(func() { _ = tree.Close() })
	const tok = "bench-token-1234"
	srv := httptest.NewServer(newHandler(tree, tok))
	b.Cleanup(srv.Close)

	for _, size := range []int{64 << 10, 1 << 20} {
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			b.SetBytes(int64(size))
			rangeHdr := fmt.Sprintf("bytes=0-%d", size-1)
			client := srv.Client()
			b.ResetTimer()
			for b.Loop() {
				req, err := http.NewRequest(http.MethodGet, srv.URL+"/http/demo/bench.parquet", nil)
				if err != nil {
					b.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+tok)
				req.Header.Set("Range", rangeHdr)
				resp, err := client.Do(req)
				if err != nil {
					b.Fatal(err)
				}
				n, err := io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if err != nil || resp.StatusCode != http.StatusPartialContent || n != int64(size) {
					b.Fatalf("status=%d n=%d err=%v", resp.StatusCode, n, err)
				}
			}
		})
	}
}
