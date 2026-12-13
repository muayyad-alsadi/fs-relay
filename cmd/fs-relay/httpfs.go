package main

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"syscall"

	"fs-relay/internal/local"
)

// serveHTTPFile streams a regular file inside a namespace with HTTP Range,
// ETag, and conditional request support via http.ServeContent.
func serveHTTPFile(tree *local.Tree, w http.ResponseWriter, r *http.Request) {
	ns, ok := validNamespace(tree, w, r)
	if !ok {
		return
	}
	rel := r.PathValue("path")
	if rel == "" {
		http.Error(w, "missing file path", http.StatusBadRequest)
		return
	}
	f, info, err := tree.OpenReadOnly(ns, rel)
	if err != nil {
		writeHTTPFileErr(w, err)
		return
	}
	defer f.Close()
	setHTTPFileHeaders(w, info)
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func setHTTPFileHeaders(w http.ResponseWriter, info os.FileInfo) {
	h := w.Header()
	h.Set("ETag", fmt.Sprintf(`"%x-%x"`, info.Size(), info.ModTime().UnixNano()))
	h.Set("Cache-Control", "private, no-cache")
	if ct := mime.TypeByExtension(filepath.Ext(info.Name())); ct != "" {
		h.Set("Content-Type", ct)
		return
	}
	h.Set("Content-Type", "application/octet-stream")
}

func writeHTTPFileErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "not found", http.StatusNotFound)
	case errors.Is(err, os.ErrPermission):
		http.Error(w, "permission denied", http.StatusForbidden)
	case errors.Is(err, syscall.EISDIR):
		http.Error(w, "is a directory", http.StatusNotFound)
	case errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ELOOP):
		http.Error(w, "bad path", http.StatusBadRequest)
	default:
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}
