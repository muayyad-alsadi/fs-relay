package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"syscall"
	"time"

	"fs-relay/internal/local"
	"fs-relay/internal/wire"
)

//go:embed ui/index.html ui/app.js ui/app.css
var uiFiles embed.FS

const (
	uiPageSize = 1000
	uiPolicy   = "default-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	// uiFilePolicy keeps a file from the tree inert, even if a browser shows it.
	uiFilePolicy = "default-src 'none'; sandbox"
)

// adminUI serves the admin page and the calls behind it.
type adminUI struct {
	hub  *hub
	tree *local.Tree
}

type uiNamespace struct {
	Name    string       `json:"name"`
	Clients []clientInfo `json:"clients"`
	Href    string       `json:"href"`
}

type uiCrumb struct {
	Name string `json:"name"`
	Href string `json:"href"`
}

type uiItem struct {
	Name  string    `json:"name"`
	Kind  string    `json:"kind"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
	Href  string    `json:"href,omitempty"`
}

// uiListing is one page of a directory. Every link comes from the server,
// because a file name that is not UTF-8 does not survive JSON.
type uiListing struct {
	Crumbs []uiCrumb `json:"crumbs"`
	Items  []uiItem  `json:"items"`
	Next   string    `json:"next,omitempty"`
	Upload string    `json:"upload"`
}

// withUI sends /ui to the admin page and leaves every other path to next.
// Without an admin token there is no page, and /ui is not found.
func withUI(h *hub, tree *local.Tree, now func() time.Time, next http.Handler) http.Handler {
	ui := http.NotFoundHandler()
	if h.adminToken != "" {
		ui = newUIHandler(h, tree, now)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ui" || strings.HasPrefix(r.URL.Path, "/ui/") {
			ui.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newUIHandler(h *hub, tree *local.Tree, now func() time.Time) http.Handler {
	u := &adminUI{hub: h, tree: tree}
	auth := uiAuth{token: h.adminToken, now: now}
	api := http.NewServeMux()
	api.HandleFunc("GET /ui/api/namespaces", u.namespaces)
	api.HandleFunc("GET /ui/api/list", u.list)
	api.HandleFunc("GET /ui/api/file", u.download)
	api.HandleFunc("PUT /ui/api/file", u.upload)

	mux := http.NewServeMux()
	mux.Handle("GET /ui", http.RedirectHandler("/ui/", http.StatusMovedPermanently))
	mux.HandleFunc("GET /ui/{$}", serveUIFile("index.html"))
	mux.HandleFunc("GET /ui/app.js", serveUIFile("app.js"))
	mux.HandleFunc("GET /ui/app.css", serveUIFile("app.css"))
	mux.HandleFunc("POST /ui/login", auth.login)
	mux.HandleFunc("POST /ui/logout", auth.logout)
	mux.Handle("/ui/api/", auth.protect(api))
	return uiHeaders(http.NewCrossOriginProtection().Handler(mux))
}

func uiHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", uiPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func serveUIFile(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, uiFiles, path.Join("ui", name))
	}
}

func (u *adminUI) namespaces(w http.ResponseWriter, _ *http.Request) {
	names, err := u.tree.Namespaces()
	if err != nil {
		writeUIErr(w, err)
		return
	}
	clients := u.hub.snapshot()
	out := make([]uiNamespace, 0, len(names))
	for _, ns := range names {
		row := uiNamespace{Name: ns, Clients: clients[ns], Href: uiLink("list", "ns", ns, "dir", "")}
		if row.Clients == nil {
			row.Clients = []clientInfo{}
		}
		out = append(out, row)
	}
	writeUIJSON(w, out)
}

func (u *adminUI) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ns, dir := q.Get("ns"), q.Get("dir")
	items, next, err := u.tree.ReadDirRel(ns, dir, q.Get("after"), uiPageSize)
	if err != nil {
		writeUIErr(w, err)
		return
	}
	out := uiListing{
		Crumbs: uiCrumbs(ns, dir),
		Items:  make([]uiItem, 0, len(items)),
		Upload: uiLink("file", "ns", ns, "dir", dir),
	}
	if next != "" {
		out.Next = uiLink("list", "ns", ns, "dir", dir, "after", next)
	}
	for _, it := range items {
		out.Items = append(out.Items, uiItem{Name: it.Name, Kind: it.Kind, Size: it.Size, MTime: it.MTime, Href: uiItemLink(ns, dir, it)})
	}
	writeUIJSON(w, out)
}

func uiItemLink(ns, dir string, it local.DirItem) string {
	rel := joinRel(dir, it.Name)
	switch it.Kind {
	case local.KindDir:
		return uiLink("list", "ns", ns, "dir", rel)
	case local.KindFile:
		return uiLink("file", "ns", ns, "path", rel)
	default:
		return ""
	}
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// uiCrumbs links the namespace and each directory down to dir.
func uiCrumbs(ns, dir string) []uiCrumb {
	out := []uiCrumb{{Name: ns, Href: uiLink("list", "ns", ns, "dir", "")}}
	if dir == "" {
		return out
	}
	end := 0
	for name := range strings.SplitSeq(dir, "/") {
		end += len(name)
		out = append(out, uiCrumb{Name: name, Href: uiLink("list", "ns", ns, "dir", dir[:end])})
		end++
	}
	return out
}

// uiLink is the address of one call. pairs holds each key and its value.
func uiLink(call string, pairs ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		q.Set(pairs[i], pairs[i+1])
	}
	return "/ui/api/" + call + "?" + q.Encode()
}

// download sends a file as an attachment, so an HTML file from the tree
// never runs as part of the admin page. It also takes the dir and name of an
// upload, so the page can ask whether a name is free.
func (u *adminUI) download(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rel := q.Get("path")
	if q.Has("name") {
		rel = joinRel(q.Get("dir"), q.Get("name"))
	}
	f, info, err := u.tree.OpenReadOnly(q.Get("ns"), rel)
	if err != nil {
		writeUIErr(w, err)
		return
	}
	defer f.Close()
	setHTTPFileHeaders(w, info)
	w.Header().Set("Content-Security-Policy", uiFilePolicy)
	w.Header().Set("Content-Disposition", attachment(path.Base(rel)))
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func attachment(name string) string {
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return "attachment"
}

// bodyStop ends the read of a request body and cancels publication when the server stops.
type bodyStop struct {
	rc     *http.ResponseController
	cancel func()
}

func (b *bodyStop) Close() error {
	b.cancel()
	return b.rc.SetReadDeadline(time.Unix(1, 0))
}

func (u *adminUI) upload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	flags := uint32(wire.RenameNoReplace)
	if q.Get("replace") == "1" {
		flags = 0
	}
	upCtx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	stop := &bodyStop{
		rc:     http.NewResponseController(w),
		cancel: func() { cancel(os.ErrDeadlineExceeded) },
	}
	u.hub.uploads.add(stop)
	defer u.hub.uploads.remove(stop)
	ns := q.Get("ns")
	up := local.Upload{NS: ns, Dir: q.Get("dir"), Name: q.Get("name"), Flags: flags}
	changes, err := u.tree.WriteFileRel(upCtx, up, r.Body)
	u.hub.evict(ns, changes)
	if errors.Is(err, local.ErrLeftBehind) {
		log.Printf("fs-relay: upload to namespace %s: %v", ns, err)
	}
	if err != nil {
		if errors.Is(context.Cause(upCtx), os.ErrDeadlineExceeded) {
			err = os.ErrDeadlineExceeded
		}
		writeUIErr(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

// uiErrs names the failures that the admin page explains to a person.
var uiErrs = []struct {
	err    error
	status int
	text   string
}{
	{syscall.EEXIST, http.StatusConflict, "this name exists"},
	{syscall.EISDIR, http.StatusConflict, "a directory has this name"},
	{syscall.ESTALE, http.StatusConflict, "the directory was moved or removed during the upload"},
	{syscall.ENOSPC, http.StatusInsufficientStorage, "no space left on the server"},
	{syscall.EDQUOT, http.StatusInsufficientStorage, "no space left on the server"},
	{syscall.EROFS, http.StatusForbidden, "the server's directory is read-only"},
	{syscall.ENAMETOOLONG, http.StatusBadRequest, "the name is too long"},
	{os.ErrDeadlineExceeded, http.StatusServiceUnavailable, "the server is stopping; the file is not stored"},
	{wire.ErrParams, http.StatusBadRequest, "bad path"},
}

func writeUIErr(w http.ResponseWriter, err error) {
	for _, e := range uiErrs {
		if errors.Is(err, e.err) {
			http.Error(w, e.text, e.status)
			return
		}
	}
	writeHTTPFileErr(w, err)
}

func writeUIJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
