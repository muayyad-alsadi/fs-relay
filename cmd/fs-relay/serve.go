package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"fs-relay/internal/local"
	"fs-relay/internal/wire"
)

func newHandler(tree *local.Tree, token string) http.Handler {
	h, _ := handler(tree, newHub(token))
	return h
}

func handler(tree *local.Tree, h *hub) (http.Handler, *rawSet) {
	h.tree = tree
	set := newRawSet()
	min, max := rawLimits(tree)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveRoot(h.adminToken != ""))
	mux.HandleFunc("POST /fs/{ns}", func(w http.ResponseWriter, r *http.Request) {
		serve(h, tree, w, r)
	})
	mux.HandleFunc("GET /ws/{ns}", func(w http.ResponseWriter, r *http.Request) {
		serveWS(h, tree, w, r)
	})
	mux.HandleFunc("GET /raw/{ns}", func(w http.ResponseWriter, r *http.Request) {
		serveRaw(h, tree, set, min, max, w, r)
	})
	mux.HandleFunc("GET /http/{ns}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		serveHTTPFile(tree, w, r)
	})
	return withUI(h, tree, time.Now, withToken(h.token, mux)), set
}

// serve handles a FlatBuffers RPC POST or long-poll join for a namespace.
func serve(h *hub, tree *local.Tree, w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	if err := wire.CheckNS(ns); err != nil {
		http.Error(w, "bad namespace", http.StatusBadRequest)
		return
	}
	if !flatbufferType(r.Header.Get("Content-Type")) {
		http.Error(w, "content type", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, wire.MaxBody)
	req, err := wire.DecodeRequest(r.Body)
	if err != nil || req.Params.Namespace != ns {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	if req.Method == wire.Join {
		if err := tree.CheckNamespace(ns); err != nil {
			writeNamespaceErr(w, ns, err)
			return
		}
		serveJoin(h, ns, w, r, req.Params.Client)
		return
	}
	needsClient := isLock(req.Method) || req.Method == wire.Release && req.Params.Fh == 0
	if needsClient && !clientSigned(h.token, req.Params.Client) {
		log.Printf("fs-relay: bad client from %s", clientIP(r))
		http.Error(w, "bad client", http.StatusBadRequest)
		return
	}
	pubParams := resolveReleaseInode(tree, req.Method, req.Params)
	res, err := tree.Call(r.Context(), req.Method, req.Params)
	publishCall(h, tree, ns, req.Method, pubParams, err)
	writeCall(w, res, err)
}

func resolveReleaseInode(tree *local.Tree, method string, p wire.Params) wire.Params {
	if method == wire.Release && p.Inode == 0 && p.Fh != 0 {
		if ino, ok := tree.InodeOf(p.Fh); ok {
			p.Inode = ino
		}
	}
	return p
}

func validNamespace(tree *local.Tree, w http.ResponseWriter, r *http.Request) (string, bool) {
	ns := r.PathValue("ns")
	if err := wire.CheckNS(ns); err != nil {
		http.Error(w, "bad namespace", http.StatusBadRequest)
		return "", false
	}
	if err := tree.CheckNamespace(ns); err != nil {
		writeNamespaceErr(w, ns, err)
		return "", false
	}
	return ns, true
}

func writeNamespaceErr(w http.ResponseWriter, ns string, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "namespace "+ns+" does not exist", http.StatusNotFound)
	case errors.Is(err, syscall.ENOTDIR):
		http.Error(w, "namespace "+ns+" is not a directory", http.StatusNotFound)
	case errors.Is(err, os.ErrPermission):
		http.Error(w, "namespace "+ns+": permission denied", http.StatusForbidden)
	default:
		http.Error(w, "namespace "+ns+": "+err.Error(), http.StatusInternalServerError)
	}
}

// publishCall broadcasts directory cache evictions and lock-release wakes after a call.
func publishCall(h *hub, tree *local.Tree, ns, method string, p wire.Params, err error) {
	if err != nil {
		if method == wire.Write {
			// A failed write may still have stored some bytes.
			h.evict(ns, tree.Changed(method, p))
		}
		if method == wire.Release {
			if _, ok := tree.TookWake(ns, p); ok {
				h.releaseAll(ns)
			}
		}
		return
	}
	h.evict(ns, tree.Changed(method, p))
	switch method {
	case wire.Setlk, wire.Setlkw, wire.Release:
		if _, ok := tree.TookWake(ns, p); ok {
			h.releaseAll(ns)
		}
	}
}

func flatbufferType(ct string) bool {
	return ct == wire.ContentType || strings.HasPrefix(ct, wire.ContentType+";")
}

func writeCall(w http.ResponseWriter, res wire.Result, err error) {
	if err == nil {
		writeResult(w, res)
		return
	}
	if errors.Is(err, wire.ErrParams) || errors.Is(err, wire.ErrUnknown) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var n syscall.Errno
	if errors.As(err, &n) && n != 0 {
		b, merr := wire.MarshalCallError(wire.Error{Code: wire.ErrnoToWire(n), Message: n.Error()})
		if merr != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		writeBody(w, http.StatusOK, b)
		return
	}
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}

func writeResult(w http.ResponseWriter, res wire.Result) {
	b, err := wire.MarshalResult(res)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	writeBody(w, http.StatusOK, b)
}

func writeBody(w http.ResponseWriter, status int, b []byte) {
	w.Header().Set("Content-Type", wire.ContentType)
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
