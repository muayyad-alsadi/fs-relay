package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

const testToken = "testtoken"

func TestSignClient(t *testing.T) {
	const id = "01234567-89ab-7def-8123-456789abcdef"
	got := signClient(testToken, id)
	const want = id + ".C7xMBPt9OEokZOE_IXQdv4dqM-tSfYIqgbeTRUj-BsI"
	if got != want || !clientSigned(testToken, got) {
		t.Fatalf("signed %s", got)
	}
	if clientSigned(testToken, id) || clientSigned("other-key", got) {
		t.Fatal("accepted an unsigned or foreign id")
	}
	flipped := got[:len(got)-1] + "A"
	if clientSigned(testToken, flipped) {
		t.Fatal("accepted a flipped signature")
	}
}

func TestNewToken(t *testing.T) {
	token, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.CheckToken(token); err != nil {
		t.Fatal(err)
	}
	if len(token) != 64 {
		t.Fatalf("len %d", len(token))
	}
}

func TestRejectToken(t *testing.T) {
	if _, err := chooseToken("short", ""); !errors.Is(err, wire.ErrTokenShort) {
		t.Fatal(err)
	}
	if _, err := chooseToken("bad+token", ""); !errors.Is(err, wire.ErrTokenChars) {
		t.Fatal(err)
	}
	got, err := chooseToken("long-enough", "")
	if err != nil || got != "long-enough" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestHubFromFlags(t *testing.T) {
	file := filepath.Join(t.TempDir(), "admin token")
	if err := os.WriteFile(file, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, admin, wantErr string
		args                 []string
	}{
		{name: "given", args: []string{"-token", "mount-tok", "-admin-token", "admin-tok"}, admin: "admin-tok"},
		{name: "from file", args: []string{"-token", "mount-tok", "-admin-token-file", file}, admin: "from-file"},
		{name: "off", args: []string{"-token", "mount-tok", "-no-ui"}},
		{name: "off with a token", args: []string{"-token", "mount-tok", "-no-ui", "-admin-token", "admin-tok"}, wantErr: "-no-ui turns off"},
		{name: "off with a file", args: []string{"-token", "mount-tok", "-no-ui", "-admin-token-file", file}, wantErr: "-no-ui turns off"},
		{name: "same token", args: []string{"-token", "mount-tok", "-admin-token", "mount-tok"}, wantErr: "must differ"},
		{name: "both sources", args: []string{"-token", "mount-tok", "-admin-token", "admin-tok", "-admin-token-file", file}, wantErr: "not both"},
		{name: "empty", args: []string{"-token", "mount-tok", "-admin-token="}, wantErr: "pass a value for -admin-token"},
		{name: "short", args: []string{"-token", "mount-tok", "-admin-token", "abc"}, wantErr: "admin token: "},
		{name: "empty mount token", args: []string{"-token=", "-no-ui"}, wantErr: "pass a value for -token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := parseHub(t, tc.args...)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || h.token != "mount-tok" || h.adminToken != tc.admin {
				t.Fatalf("got %+v %v", h, err)
			}
		})
	}
	h, err := parseHub(t)
	if err != nil || wire.CheckToken(h.token) != nil || wire.CheckToken(h.adminToken) != nil || h.token == h.adminToken {
		t.Fatalf("made %+v %v", h, err)
	}
}

func parseHub(t *testing.T, args ...string) (*hub, error) {
	t.Helper()
	set := flag.NewFlagSet("fs-relay", flag.ContinueOnError)
	access := newHubFlags(set)
	if err := set.Parse(args); err != nil {
		t.Fatal(err)
	}
	return access.hub()
}

func TestTokenGate(t *testing.T) {
	logs := captureLog(t)
	tree := newTestTree(t)
	t.Cleanup(func() { _ = tree.Close() })
	srv := httptest.NewServer(newHandler(tree, testToken))
	t.Cleanup(srv.Close)
	body, err := wire.MarshalRequest(wire.Mkdir, wire.Params{Namespace: "demo", Inode: 1, Name: "sub", Mode: 0o755})
	if err != nil {
		t.Fatal(err)
	}
	missing := postAs(t, srv.URL, body, "")
	if missing.code != http.StatusUnauthorized || missing.why != "missing token" {
		t.Fatalf("missing %+v", missing)
	}
	wrong := postAs(t, srv.URL, body, "not-the-one")
	if wrong.code != http.StatusUnauthorized || wrong.why != "wrong token" {
		t.Fatalf("wrong %+v", wrong)
	}
	folded := postAs(t, srv.URL, body, "TestToken")
	if folded.code != http.StatusUnauthorized || folded.why != "wrong token" {
		t.Fatalf("case %+v", folded)
	}
	ok := postAs(t, srv.URL, body, testToken)
	if ok.code != http.StatusOK {
		t.Fatalf("ok %d %s", ok.code, ok.why)
	}
	got := logs.String()
	if !strings.Contains(got, "missing token from 127.0.0.1") || !strings.Contains(got, "wrong token from 127.0.0.1") {
		t.Fatalf("log %q", got)
	}
}

func TestForgedClient(t *testing.T) {
	logs := captureLog(t)
	tree := newTestTree(t)
	t.Cleanup(func() { _ = tree.Close() })
	srv := httptest.NewServer(newHandler(tree, testToken))
	t.Cleanup(srv.Close)
	bare := "01234567-89ab-7def-8123-456789abcdef"
	if code := joinStatus(t, srv.URL, bare); code != http.StatusBadRequest {
		t.Fatalf("bare %d", code)
	}
	signed := signClient(testToken, bare)
	flipped := signed[:len(signed)-1] + "A"
	if code := joinStatus(t, srv.URL, flipped); code != http.StatusBadRequest {
		t.Fatalf("flipped %d", code)
	}
	if code := joinStatus(t, srv.URL, signed); code != http.StatusOK {
		t.Fatalf("signed %d", code)
	}
	if !strings.Contains(logs.String(), "bad client from 127.0.0.1") {
		t.Fatalf("log %q", logs.String())
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func freshID(t *testing.T) string {
	t.Helper()
	raw, err := newID()
	if err != nil {
		t.Fatal(err)
	}
	return signClient(testToken, raw)
}

type gateReply struct {
	code int
	why  string
}

func postAs(t *testing.T, base string, body []byte, token string) gateReply {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/fs/demo", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", wire.ContentType)
	if token != "" {
		req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+token)
	}
	resp, raw := doRequest(t, req)
	var msg struct {
		Error wire.Error `json:"error"`
	}
	_ = json.Unmarshal(raw, &msg)
	if resp.StatusCode == http.StatusUnauthorized && msg.Error.Code != http.StatusUnauthorized {
		t.Fatalf("error code %d", msg.Error.Code)
	}
	return gateReply{code: resp.StatusCode, why: msg.Error.Message}
}

func joinStatus(t *testing.T, base, id string) int {
	t.Helper()
	body, err := wire.MarshalRequest(wire.Join, wire.Params{Namespace: "demo", Client: id})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/fs/demo", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", wire.ContentType)
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestChooseTokenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := chooseToken("", path)
	if err != nil || got != "file-token" {
		t.Fatalf("file token %q %v", got, err)
	}
	if _, err := chooseToken("given-token", path); err == nil {
		t.Fatal("accepted both sources")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := chooseToken("", path); err == nil || !strings.Contains(err.Error(), "readable by other users") {
		t.Fatalf("mode: %v", err)
	}

	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := chooseToken("", empty); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty: %v", err)
	}

	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("bad+token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := chooseToken("", bad); !errors.Is(err, wire.ErrTokenChars) {
		t.Fatalf("chars: %v", err)
	}

	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, bytes.Repeat([]byte("a"), 4097), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := chooseToken("", big); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized: %v", err)
	}

	if _, err := chooseToken("", filepath.Join(dir, "missing")); err == nil {
		t.Fatal("accepted a missing file")
	}
}

func TestTokenFileOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("file-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	owner := os.Geteuid()
	if err := checkTokenFile(path, info, owner); err != nil {
		t.Fatal(err)
	}
	err = checkTokenFile(path, info, owner+1)
	if owner != 0 && (err == nil || !strings.Contains(err.Error(), "belongs to another user")) {
		t.Fatalf("a file of uid %d for uid %d: %v", owner, owner+1, err)
	}
	if owner == 0 && err != nil {
		t.Fatalf("a file of root: %v", err)
	}
}

func TestChooseTokenFileFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := chooseToken("", fifo)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("fifo: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked on the FIFO")
	}
}
