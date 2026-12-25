package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"fs-relay/internal/client"
	"fs-relay/internal/wire"
)

type uiFixture struct {
	srv  *httptest.Server
	hub  *hub
	demo string
	now  time.Time
}

// newUIFixture serves the namespace demo with files, a map of path to body.
func newUIFixture(t *testing.T, files map[string]string) *uiFixture {
	t.Helper()
	tree, dir := newTestTreeDir(t)
	for rel, body := range files {
		full := filepath.Join(dir, "demo", rel)
		if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o755), os.WriteFile(full, []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	fx := &uiFixture{hub: newHub(testToken), demo: filepath.Join(dir, "demo"), now: time.Now()}
	fx.hub.adminToken = testAdminToken
	plain, _ := handler(tree, fx.hub)
	ui := withUI(fx.hub, tree, func() time.Time { return fx.now }, plain)
	fx.srv = httptest.NewServer(ui)
	t.Cleanup(fx.srv.Close)
	return fx
}

// send makes one request. Each header is "Name: value".
func (fx *uiFixture) send(t *testing.T, method, target, body string, headers ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, fx.srv.URL+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range headers {
		k, v, _ := strings.Cut(h, ": ")
		req.Header.Set(k, v)
	}
	res, b := doRequest(t, req)
	return res, string(b)
}

// login signs in and returns the Cookie header line.
func (fx *uiFixture) login(t *testing.T) string {
	t.Helper()
	res, body := fx.send(t, http.MethodPost, "/ui/login", `{"token":"`+testAdminToken+`"}`)
	if res.StatusCode != http.StatusNoContent || len(res.Cookies()) != 1 {
		t.Fatalf("login %d %q", res.StatusCode, body)
	}
	c := res.Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/ui" || c.Secure {
		t.Fatalf("cookie %+v", c)
	}
	if strings.Contains(c.Value, testAdminToken) {
		t.Fatal("the cookie holds the token")
	}
	return "Cookie: " + c.Name + "=" + c.Value
}

const (
	testAdminToken = "test-admin-token"
	bearerLine     = "Authorization: Bearer " + testAdminToken
)

func TestUILogin(t *testing.T) {
	fx := newUIFixture(t, nil)
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{name: "wrong", body: `{"token":"wrong-token"}`, want: http.StatusUnauthorized},
		{name: "mount token", body: `{"token":"` + testToken + `"}`, want: http.StatusUnauthorized},
		{name: "missing", body: `{}`, want: http.StatusUnauthorized},
		{name: "not json", body: `token`, want: http.StatusBadRequest},
		{name: "too large", body: `{"token":"` + strings.Repeat("a", uiLoginBody) + `"}`, want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, _ := fx.send(t, http.MethodPost, "/ui/login", tc.body)
			if res.StatusCode != tc.want || len(res.Cookies()) != 0 {
				t.Fatalf("status %d, cookies %v", res.StatusCode, res.Cookies())
			}
		})
	}
	res, _ := fx.send(t, http.MethodPost, "/ui/login", `{"token":"`+testAdminToken+`"}`, "X-Forwarded-Proto: https")
	if c := res.Cookies(); len(c) != 1 || !c[0].Secure {
		t.Fatalf("cookie behind TLS %+v", c)
	}
	res, _ = fx.send(t, http.MethodPost, "/ui/logout", "")
	if c := res.Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		t.Fatalf("cookie after sign out %+v", c)
	}
}

func TestUILoginStalls(t *testing.T) {
	auth := uiAuth{token: testAdminToken, now: time.Now, loginWait: 20 * time.Millisecond}
	srv := httptest.NewServer(http.HandlerFunc(auth.login))
	t.Cleanup(srv.Close)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "POST /ui/login HTTP/1.1\r\nHost: x\r\nContent-Length: 9\r\n\r\n{"); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestUINeedsSession(t *testing.T) {
	fx := newUIFixture(t, map[string]string{"f": "x"})
	cookie := fx.login(t)
	soon := fx.now.Add(time.Hour).Unix()
	other := uiAuth{token: testToken}.value(soon)
	client := signClient(testToken, freshID(t))
	routes := []struct{ method, target string }{
		{http.MethodGet, "/ui/api/namespaces"},
		{http.MethodGet, "/ui/api/list?ns=demo"},
		{http.MethodGet, "/ui/api/file?ns=demo&path=f"},
		{http.MethodPut, "/ui/api/file?ns=demo&name=g"},
	}
	for _, tc := range []struct {
		name, header string
		later        time.Duration
		ok           bool
	}{
		{name: "none", header: "X-None: 1"},
		{name: "cookie", header: cookie, ok: true},
		{name: "bearer", header: bearerLine, ok: true},
		{name: "mount bearer", header: "Authorization: Bearer " + testToken},
		{name: "mount token", header: "Cookie: " + uiCookie + "=" + other},
		{name: "changed expiry", header: strings.Replace(cookie, "=", "=9", 1)},
		{name: "mount id", header: "Cookie: " + uiCookie + "=" + client},
		{name: "empty", header: "Cookie: " + uiCookie + "="},
		{name: "expired", header: cookie, later: uiSession + time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := fx.now
			fx.now = start.Add(tc.later)
			defer func() { fx.now = start }()
			for _, rt := range routes {
				_ = os.Remove(filepath.Join(fx.demo, "g"))
				res, body := fx.send(t, rt.method, rt.target, "", tc.header)
				if ok := res.StatusCode < 300; ok != tc.ok || !ok && res.StatusCode != http.StatusUnauthorized {
					t.Fatalf("%s %s: %d %q", rt.method, rt.target, res.StatusCode, body)
				}
			}
		})
	}
	for _, rt := range []struct{ method, target string }{
		{http.MethodGet, "/http/demo/f"},
		{http.MethodGet, "/ws/demo"},
		{http.MethodGet, "/raw/demo"},
		{http.MethodPost, "/fs/demo"},
	} {
		for _, header := range []string{cookie, bearerLine} {
			if res, _ := fx.send(t, rt.method, rt.target, "", header); res.StatusCode != http.StatusUnauthorized {
				t.Fatalf("%s opened %s: %d", header, rt.target, res.StatusCode)
			}
		}
	}
}

func TestNoUI(t *testing.T) {
	for _, tc := range []struct {
		name, admin string
		status      int
		link        bool
	}{
		{name: "on", admin: testAdminToken, status: http.StatusOK, link: true},
		{name: "off", status: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hnd, _ := handler(newTestTree(t), newAdminHub(testToken, tc.admin))
			fx := &uiFixture{srv: httptest.NewServer(hnd)}
			t.Cleanup(fx.srv.Close)
			if res, _ := fx.send(t, http.MethodGet, "/ui/", ""); res.StatusCode != tc.status {
				t.Fatalf("/ui/ %d", res.StatusCode)
			}
			_, page := fx.send(t, http.MethodGet, "/", "", "Accept: text/html")
			if strings.Contains(page, `href="/ui/"`) != tc.link {
				t.Fatalf("link in the welcome page: want %v", tc.link)
			}
		})
	}
}

func TestUIRefusesOtherSites(t *testing.T) {
	fx := newUIFixture(t, nil)
	cookie := fx.login(t)
	for _, tc := range []struct{ method, target, header string }{
		{http.MethodPut, "/ui/api/file?ns=demo&name=x", "Origin: http://evil.example"},
		{http.MethodPut, "/ui/api/file?ns=demo&name=x", "Sec-Fetch-Site: cross-site"},
		{http.MethodPost, "/ui/login", "Origin: http://evil.example"},
		{http.MethodPost, "/ui/logout", "Sec-Fetch-Site: same-site"},
	} {
		res, _ := fx.send(t, tc.method, tc.target, "x", cookie, tc.header)
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s %s: %d", tc.method, tc.target, tc.header, res.StatusCode)
		}
	}
	if _, err := os.Stat(filepath.Join(fx.demo, "x")); !os.IsNotExist(err) {
		t.Fatalf("stored %v", err)
	}
	res, _ := fx.send(t, http.MethodPut, "/ui/api/file?ns=demo&name=x", "x", cookie, "Origin: "+fx.srv.URL)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("same origin %d", res.StatusCode)
	}
}

func TestUIPageIsPublicAndClosed(t *testing.T) {
	fx := newUIFixture(t, nil)
	for target, ct := range map[string]string{"/ui": "text/html", "/ui/": "text/html", "/ui/app.js": "text/javascript", "/ui/app.css": "text/css"} {
		res, _ := fx.send(t, http.MethodGet, target, "")
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), ct) {
			t.Fatalf("%s: %d %s", target, res.StatusCode, res.Header.Get("Content-Type"))
		}
		if got := res.Header.Get("Content-Security-Policy"); got != uiPolicy {
			t.Fatalf("%s policy %q", target, got)
		}
	}
	for _, target := range []string{"/ui/../http/demo/f", "/ui/none"} {
		if res, _ := fx.send(t, http.MethodGet, target, ""); res.StatusCode < 400 {
			t.Fatalf("%s: %d", target, res.StatusCode)
		}
	}
}

func TestUINamespacesHideSignature(t *testing.T) {
	fx := newUIFixture(t, nil)
	join := dialJoin(t, fx.srv.Client(), fx.srv.URL, "")
	defer join.cancel()
	ws, err := client.Dial(context.Background(), fx.srv.URL, "demo", testToken)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	gone, err := fx.hub.attach("demo", "", true, func() {})
	if err != nil {
		t.Fatal(err)
	}
	fx.hub.detach("demo", gone)

	_, body := fx.send(t, http.MethodGet, "/ui/api/namespaces", "", bearerLine)
	var got []uiNamespace
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "demo" || len(got[0].Clients) != 2 {
		t.Fatalf("got %s", body)
	}
	kinds := map[string]string{}
	for _, c := range got[0].Clients {
		kinds[c.ID] = c.Transport
	}
	for signed, transport := range map[string]string{join.id: "join", ws.ID(): "ws"} {
		id, sig, _ := strings.Cut(signed, ".")
		if kinds[id] != transport || strings.Contains(body, sig) {
			t.Fatalf("%s mount in %s", transport, body)
		}
	}
}

func (fx *uiFixture) list(t *testing.T, target string) uiListing {
	t.Helper()
	res, body := fx.send(t, http.MethodGet, target, "", bearerLine)
	var out uiListing
	if err := json.Unmarshal([]byte(body), &out); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %q", target, res.StatusCode, body)
	}
	return out
}

// TestUILinks walks down by the links of the page, with names that need care.
func TestUILinks(t *testing.T) {
	const odd = "a&b #1 <i>?%"
	fx := newUIFixture(t, map[string]string{"sub/" + odd + `/naïve;"q".txt`: "found"})
	page := fx.list(t, "/ui/api/list?ns=demo")
	for range 2 {
		page = fx.list(t, page.Items[0].Href)
	}
	if len(page.Crumbs) != 3 || page.Crumbs[2].Name != odd {
		t.Fatalf("crumbs %+v", page.Crumbs)
	}
	res, body := fx.send(t, http.MethodGet, page.Items[0].Href, "", bearerLine)
	if res.StatusCode != http.StatusOK || body != "found" {
		t.Fatalf("download %d %q", res.StatusCode, body)
	}
	if res, _ = fx.send(t, http.MethodHead, page.Upload+"&name="+url.QueryEscape(`naïve;"q".txt`), "", bearerLine); res.StatusCode != http.StatusOK {
		t.Fatalf("taken name %d", res.StatusCode)
	}
	if res, _ = fx.send(t, http.MethodHead, page.Upload+"&name=free", "", bearerLine); res.StatusCode != http.StatusNotFound {
		t.Fatalf("free name %d", res.StatusCode)
	}
	if up := fx.list(t, page.Crumbs[1].Href); up.Items[0].Name != odd {
		t.Fatalf("up %+v", up)
	}
	res, body = fx.send(t, http.MethodPut, page.Upload+"&name="+url.QueryEscape("n&w"), "in", bearerLine)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("upload %d %q", res.StatusCode, body)
	}
	if got, err := os.ReadFile(filepath.Join(fx.demo, "sub", odd, "n&w")); err != nil || string(got) != "in" {
		t.Fatalf("stored %q %v", got, err)
	}
}

func TestUIDownload(t *testing.T) {
	fx := newUIFixture(t, map[string]string{"page.html": "<script>alert(1)</script>"})
	if err := errors.Join(os.Symlink("/etc/passwd", filepath.Join(fx.demo, "out")), os.Symlink("page.html", filepath.Join(fx.demo, "in"))); err != nil {
		t.Fatal(err)
	}
	res, body := fx.send(t, http.MethodGet, "/ui/api/file?ns=demo&path=page.html", "", bearerLine, "Range: bytes=0-7")
	if res.StatusCode != http.StatusPartialContent || body != "<script>" {
		t.Fatalf("range %d %q", res.StatusCode, body)
	}
	for k, want := range map[string]string{
		"Content-Disposition":     "attachment; filename=page.html",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": uiFilePolicy,
	} {
		if got := res.Header.Get(k); got != want {
			t.Fatalf("%s = %q", k, got)
		}
	}
	for path, want := range map[string]int{
		"":          http.StatusBadRequest,
		"../demo/f": http.StatusBadRequest,
		"out":       http.StatusBadRequest,
		"in":        http.StatusOK,
		"gone":      http.StatusNotFound,
	} {
		res, _ := fx.send(t, http.MethodGet, uiLink("file", "ns", "demo", "path", path), "", bearerLine)
		if res.StatusCode != want {
			t.Fatalf("%q: %d, want %d", path, res.StatusCode, want)
		}
	}
}

func TestUIUploadRefusals(t *testing.T) {
	fx := newUIFixture(t, map[string]string{"old": "old", "dir/f": ""})
	for _, tc := range []struct {
		name  string
		pairs []string
		want  int
	}{
		{name: "exists", pairs: []string{"ns", "demo", "name", "old"}, want: http.StatusConflict},
		{name: "directory", pairs: []string{"ns", "demo", "name", "dir", "replace", "1"}, want: http.StatusConflict},
		{name: "slash", pairs: []string{"ns", "demo", "name", "a/b"}, want: http.StatusBadRequest},
		{name: "dot dot", pairs: []string{"ns", "demo", "name", ".."}, want: http.StatusBadRequest},
		{name: "no name", pairs: []string{"ns", "demo"}, want: http.StatusBadRequest},
		{name: "long name", pairs: []string{"ns", "demo", "name", strings.Repeat("n", 300)}, want: http.StatusBadRequest},
		{name: "climbs", pairs: []string{"ns", "demo", "dir", "../x", "name", "f"}, want: http.StatusBadRequest},
		{name: "bad namespace", pairs: []string{"ns", "..", "name", "f"}, want: http.StatusBadRequest},
		{name: "no namespace", pairs: []string{"ns", "none", "name", "f"}, want: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, body := fx.send(t, http.MethodPut, uiLink("file", tc.pairs...), "new", bearerLine)
			if res.StatusCode != tc.want {
				t.Fatalf("%d %q, want %d", res.StatusCode, body, tc.want)
			}
		})
	}
	if b, err := os.ReadFile(filepath.Join(fx.demo, "old")); err != nil || !bytes.Equal(b, []byte("old")) {
		t.Fatalf("old = %q %v", b, err)
	}
}

// TestUIUploadStops leaves an upload open while the server stops.
func TestUIUploadStops(t *testing.T) {
	fx := newUIFixture(t, nil)
	conn, err := net.Dial("tcp", fx.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, stop := range []func(){func() { fx.awaitTemp(t) }, func() {}} {
		if _, err := io.WriteString(conn, "PUT /ui/api/file?ns=demo&name=f HTTP/1.1\r\nHost: x\r\n"+bearerLine+"\r\nContent-Length: 9\r\n\r\nhalf"); err != nil {
			t.Fatal(err)
		}
		stop()
		fx.hub.uploads.closeAll()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status %d", res.StatusCode)
		}
		if left, err := os.ReadDir(fx.demo); err != nil || len(left) != 0 {
			t.Fatalf("left %v %v", left, err)
		}
		if conn, err = net.Dial("tcp", fx.srv.Listener.Addr().String()); err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
}

// awaitTemp waits until an upload has its temporary file.
func (fx *uiFixture) awaitTemp(t *testing.T) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); runtime.Gosched() {
		if names, err := os.ReadDir(fx.demo); err == nil && len(names) > 0 {
			return
		}
	}
	t.Fatal("the upload did not start")
}

// TestUIUploadReportsTemp cuts an upload that a mount has listed.
func TestUIUploadReportsTemp(t *testing.T) {
	fx := newUIFixture(t, nil)
	ws, err := client.Dial(context.Background(), fx.srv.URL, "demo", testToken)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	conn, err := net.Dial("tcp", fx.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "PUT /ui/api/file?ns=demo&name=f HTTP/1.1\r\nHost: x\r\n"+bearerLine+"\r\nContent-Length: 9\r\n\r\nhalf"); err != nil {
		t.Fatal(err)
	}
	fx.awaitTemp(t)
	res, err := ws.Call(context.Background(), wire.Readdir, wire.Params{Inode: 1})
	if err != nil || len(res.Entries) != 1 {
		t.Fatalf("listed %+v %v", res.Entries, err)
	}
	conn.Close()
	if got := awaitChange(t, ws.Events()); got.Parent != 1 || got.Name != res.Entries[0].Name {
		t.Fatalf("evicted %+v, want %s", got, res.Entries[0].Name)
	}
}

func TestUIUploadEvicts(t *testing.T) {
	fx := newUIFixture(t, map[string]string{"f": "old", "seen/x": ""})
	ws, err := client.Dial(context.Background(), fx.srv.URL, "demo", testToken)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	join := dialJoin(t, fx.srv.Client(), fx.srv.URL, "")
	defer join.cancel()
	if _, err := ws.Call(context.Background(), wire.Readdir, wire.Params{Inode: 1}); err != nil {
		t.Fatal(err)
	}

	res, body := fx.send(t, http.MethodPut, "/ui/api/file?ns=demo&name=f&replace=1", "new", bearerLine)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
	if got := awaitEvict(t, join.lines); got.Parent != 1 || got.Name != "f" {
		t.Fatalf("join %+v", got)
	}
	if got := awaitChange(t, ws.Events()); got.Parent != 1 || got.Name != "f" {
		t.Fatalf("ws %+v", got)
	}
}
