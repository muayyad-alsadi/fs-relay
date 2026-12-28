package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestUISeamNamespacesAndList(t *testing.T) {
	fx := newUIFixture(t, map[string]string{
		"readme.txt":     "hello",
		"sub/nested.txt": "deep",
	})
	cookie := fx.login(t)

	res, body := fx.send(t, http.MethodGet, "/ui/api/namespaces", "", cookie)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("namespaces status=%d body=%q", res.StatusCode, body)
	}
	var namespaces []uiNamespace
	if err := json.Unmarshal([]byte(body), &namespaces); err != nil {
		t.Fatal(err)
	}
	if len(namespaces) != 1 || namespaces[0].Name != "demo" {
		t.Fatalf("namespaces=%+v", namespaces)
	}

	res, body = fx.send(t, http.MethodGet, namespaces[0].Href, "", cookie)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list root status=%d body=%q", res.StatusCode, body)
	}
	var root uiListing
	if err := json.Unmarshal([]byte(body), &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Crumbs) != 1 || len(root.Items) != 2 {
		t.Fatalf("root listing=%+v", root)
	}

	res, body = fx.send(t, http.MethodGet, "/ui/api/list?ns=demo&dir=sub", "", cookie)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list sub status=%d body=%q", res.StatusCode, body)
	}
	var sub uiListing
	if err := json.Unmarshal([]byte(body), &sub); err != nil {
		t.Fatal(err)
	}
	if len(sub.Crumbs) != 2 || len(sub.Items) != 1 || sub.Items[0].Name != "nested.txt" {
		t.Fatalf("sub listing=%+v", sub)
	}
}

func TestUISeamUploadAndDownload(t *testing.T) {
	fx := newUIFixture(t, nil)
	cookie := fx.login(t)

	res, body := fx.send(t, http.MethodPut, "/ui/api/file?ns=demo&dir=&name=hello.txt", "hello seam", cookie)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("upload status=%d body=%q", res.StatusCode, body)
	}
	res, _ = fx.send(t, http.MethodPut, "/ui/api/file?ns=demo&dir=&name=hello.txt", "dup", cookie)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate upload status=%d, want 409", res.StatusCode)
	}
	res, body = fx.send(t, http.MethodPut, "/ui/api/file?ns=demo&dir=&name=hello.txt&replace=1", "replaced", cookie)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("replace upload status=%d body=%q", res.StatusCode, body)
	}

	for _, target := range []string{
		"/ui/api/file?ns=demo&path=hello.txt",
		"/ui/api/file?ns=demo&dir=&name=hello.txt",
	} {
		res, body = fx.send(t, http.MethodGet, target, "", cookie)
		if res.StatusCode != http.StatusOK || body != "replaced" {
			t.Fatalf("download %s: status=%d body=%q", target, res.StatusCode, body)
		}
		if !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
			t.Fatalf("missing attachment disposition: %q", res.Header.Get("Content-Disposition"))
		}
		if res.Header.Get("Content-Security-Policy") != uiFilePolicy {
			t.Fatalf("unexpected CSP: %q", res.Header.Get("Content-Security-Policy"))
		}
	}
}

func TestUISeamErrors(t *testing.T) {
	fx := newUIFixture(t, nil)
	cookie := fx.login(t)

	cases := []struct {
		name   string
		target string
		want   int
	}{
		{name: "traversal", target: "/ui/api/file?ns=demo&path=../secret", want: http.StatusBadRequest},
		{name: "missing file", target: "/ui/api/file?ns=demo&path=nope.txt", want: http.StatusNotFound},
		{name: "missing ns", target: "/ui/api/list?ns=missing&dir=", want: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, body := fx.send(t, http.MethodGet, tc.target, "", cookie)
			if res.StatusCode != tc.want {
				t.Fatalf("%s: status=%d want=%d body=%q", tc.name, res.StatusCode, tc.want, body)
			}
		})
	}
}
