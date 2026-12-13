# Facts: Add authenticated HTTP Range file serving for DuckDB httpfs

## Architectural Invariants & Constraints
- Five-package rule (`AGENTS.md`): `internal/local` owns all `os` calls and path confinement; `cmd/fs-relay` owns `net/http` handlers. Do not add a sixth package.
- Go 1.26.0 (`go.mod`), standard library only, `CGO_ENABLED=0`.
- Keep `/fs/{ns}`, `/ws/{ns}`, and `/raw/{ns}` untouched on the existing `http.ServeMux` in `cmd/fs-relay/serve.go`.
- Housekeeping runs through `just` (`just verify`, `just lint`, `just complexity <pkg>`).
- Visible behavior changes update `SPEC.md`, `ROADMAP.md`, `README.md`, and add `docs/changelog.d/duckdb-httpfs.md`.

## Verified Current State
- `go.mod:3`: `go 1.26.0` — stdlib `os.OpenRoot` / `(*os.Root).OpenFile` is available on both Linux (`openat2` with `RESOLVE_BENEATH`) and Darwin.
- `cmd/fs-relay/serve.go:19-35`: `handler(tree, h)` creates `mux := http.NewServeMux()`, registers `GET /{$}`, `POST /fs/{ns}`, `GET /ws/{ns}`, and `GET /raw/{ns}`, and wraps the entire mux with `withToken(h.token, mux)`.
- `cmd/fs-relay/token.go:89-106`: `withToken` skips auth only for `r.URL.Path == "/"`, passes the unwrapped `http.ResponseWriter` to `next`, and returns `401 Unauthorized` on missing or wrong Bearer token.
- `cmd/fs-relay/serve.go:72-83`: `writeNamespaceErr` maps `os.ErrNotExist` and `syscall.ENOTDIR` to `404`, `os.ErrPermission` to `403`, and other errors to `500`.
- `internal/local/tree.go:128-140`: `Tree.CheckNamespace(ns)` runs `wire.CheckNS(ns)` and `os.Lstat(filepath.Join(t.root, ns))`, returning `syscall.ENOTDIR` if not a directory.
- `internal/local/path.go:86-125`: `Tree.abs(ns, rel)` checks `inside(realDir, realParent)` for the parent directory only — it does **not** confine symlinks on the final path component.

## Critical Failure Modes & Controls
- **TOCTOU symlink race**: Checking `filepath.EvalSymlinks` then calling `os.Open` leaves a race window. Use `os.OpenRoot(nsDir)` + `root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)` so the kernel/root enforces confinement atomically while still allowing relative symlinks inside `data/<ns>/`.
- **FIFO open hang**: Opening a named pipe without `O_NONBLOCK` blocks the HTTP goroutine until a writer opens it. Passing `syscall.O_NONBLOCK` and checking `info.Mode().IsRegular()` after `f.Stat()` rejects FIFOs, sockets, and devices immediately with `syscall.EINVAL` (and directories with `syscall.EISDIR`).
- **ServeMux `GET`/`HEAD` & percent-encoded traversal**: In Go 1.22+ `http.ServeMux`, a single `GET /http/{ns}/{path...}` pattern matches both `GET` and `HEAD` (and returns `405` for `POST`/`PUT`). Percent-encoded `%2e%2e` arrives decoded in `r.PathValue("path")`, and `GET /http/{ns}/` yields an empty `path`; reject empty `rel` and let `under` + `os.Root` reject traversal with `syscall.EINVAL`.
- **DuckDB `httpfs` range coherence & MIME sniff overhead**: `http.ServeContent` does not emit `ETag` unless set beforehand, and it reads 512 bytes + seeks back to 0 when `Content-Type` is unset and `mime.TypeByExtension` is empty (as with `.parquet`). Set a strong `ETag` (`"<size-hex>-<mtime-ns-hex>"`), `Cache-Control: private, no-cache`, and fallback `Content-Type: application/octet-stream` before calling `http.ServeContent` on the unwrapped `w` (keeping Linux `sendfile(2)` active).

## File & Interface Contracts
- Fixed signature in `internal/local`:
  ```go
  // OpenReadOnly opens a regular file inside namespace ns at relative slash-path rel
  // for read-only streaming, refusing directories, non-regular files, and escapes outside data/<ns>.
  func (t *Tree) OpenReadOnly(ns, rel string) (*os.File, os.FileInfo, error)
  ```
- Route in `cmd/fs-relay`:
  - `GET /http/{ns}/{path...}` (handles both `GET` and `HEAD`; `405` for other methods).
- Downstream reuse: Issue #48 (`admin-web-ui`) plans to reuse `OpenReadOnly` for file downloads.
- Relevant files:
  - `internal/local/path.go`
  - `internal/local/local_test.go`
  - `cmd/fs-relay/serve.go`
  - `cmd/fs-relay/httpfs.go`
  - `cmd/fs-relay/httpfs_test.go`
  - `SPEC.md`
  - `ROADMAP.md`
  - `README.md`
  - `docs/changelog.d/duckdb-httpfs.md`

## Git Pin Points
- goal created: `3db0215`
- goal claimed: `3db0215`
