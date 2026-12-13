# Plan: Add authenticated HTTP Range file serving for DuckDB httpfs

Read `facts.md` and `docs/agents/golang.md` first. Work on a dedicated feature
branch from `main`. Batch file edits with `.agents/ap.py --verify`.

## Execution Steps

- [x] **T1 — Add race-free `OpenReadOnly` in `internal/local`**
  - Goal: open a regular file inside `data/<ns>/` for read-only streaming without TOCTOU symlink races or FIFO hangs.
  - Files: `internal/local/path.go`, `internal/local/local_test.go`.
  - Requirements:
    1. Add `func (t *Tree) OpenReadOnly(ns, rel string) (*os.File, os.FileInfo, error)`.
    2. Validate `ns` with `t.CheckNamespace(ns)`; reject empty `rel`, absolute paths, or `..` via `under` guard with `syscall.EINVAL`.
    3. Open the data root via `os.OpenRoot(t.root)`, open `ns` with `O_NOFOLLOW` to verify it is a real directory, open `dataRoot.OpenRoot(ns)` and verify `os.SameFile` against the `O_NOFOLLOW` descriptor, then open target via `nsRoot.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)`. Preserve underlying `syscall.Errno` values (e.g. `EMFILE`, `EIO`, `ENOENT`, `EACCES`) and map unclassified root-escape errors (`EXDEV` or non-errno escape) to `syscall.EINVAL`.
    4. Call `info, err := f.Stat()`; if `info.IsDir()` close `f` and return `syscall.EISDIR`; if `!info.Mode().IsRegular()` close `f` and return `syscall.EINVAL`.
  - Acceptance:
    - AC-1.1: Valid regular file in `data/<ns>/sub/file.bin` returns open `*os.File` and `os.FileInfo`.
    - AC-1.2: Relative traversal (`../secret`), absolute path (`/etc/passwd`), symlink pointing outside `data/<ns>/`, and absolute symlink all fail with `syscall.EINVAL` without leaking bytes.
    - AC-1.3: Relative symlink pointing to a regular file inside `data/<ns>/` succeeds.
    - AC-1.4: Directory target fails with `syscall.EISDIR`; FIFO (`syscall.Mkfifo`) fails immediately with `syscall.EINVAL` (no hang); missing file or missing namespace fails with `os.ErrNotExist`.

- [x] **T2 — Add HTTP Range handler, headers, and benchmarks in `cmd/fs-relay`**
  - Goal: serve `GET`/`HEAD /http/{ns}/{path...}` behind `withToken` using `http.ServeContent` with `ETag`, `Cache-Control`, zero-sniff fallback MIME type, and loopback range benchmarks.
  - Files: `cmd/fs-relay/httpfs.go`, `cmd/fs-relay/serve.go`, `cmd/fs-relay/httpfs_test.go`.
  - Requirements:
    1. Register `GET /http/{ns}/{path...}` on `mux` in `handler()` (`cmd/fs-relay/serve.go`) so Go's `ServeMux` serves both `GET` and `HEAD` (returning `405` on `POST`/`PUT`) under `withToken`.
    2. In `cmd/fs-relay/httpfs.go`, validate `ns` via `wire.CheckNS(ns)` (`400`) and `tree.CheckNamespace(ns)` (`writeNamespaceErr`), and reject empty `rel` (`400`).
    3. Call `tree.OpenReadOnly(ns, rel)` and map errors cleanly: `os.ErrNotExist` -> `404`, `os.ErrPermission` -> `403`, `syscall.EISDIR` -> `404` (or `400`, documented in `SPEC.md`), `syscall.EINVAL` -> `400`, other -> `500`.
    4. Before `http.ServeContent(w, r, info.Name(), info.ModTime(), f)`, set:
       - `ETag`: strong tag from size and mtime nanos (`"<size-hex>-<mtime-ns-hex>"`) so `http.ServeContent` enforces `If-None-Match` and `If-Range`.
       - `Cache-Control: private, no-cache`.
       - `Content-Type`: use `mime.TypeByExtension(filepath.Ext(info.Name()))`, falling back to `application/octet-stream` so `.parquet` skips the 512-byte sniff `Read`+`Seek`.
    5. Keep `w` unwrapped so Linux `sendfile(2)` stays active inside `http.ServeContent`.
    6. Add table-driven unit tests and a `BenchmarkHTTPFSRange` loopback benchmark (64 KiB and 1 MiB range reads) in `cmd/fs-relay/httpfs_test.go`.
  - Acceptance:
    - AC-2.1: `GET /http/demo/file.bin` with `Range: bytes=100-199` and valid Bearer token returns `206`, `Content-Length: 100`, `Content-Range: bytes 100-199/<size>`, `ETag`, `Cache-Control`, and exact bytes `100..199`.
    - AC-2.2: Multi-range returns `206` (`multipart/byteranges`); out-of-bounds range returns `416`; `If-None-Match` with matching `ETag` returns `304`; `If-Range` with stale `ETag` returns `200` full body.
    - AC-2.3: `HEAD /http/demo/file.bin` returns `200`, `Accept-Ranges: bytes`, `Content-Length`, `ETag`, and empty body; `POST /http/demo/file.bin` returns `405`.
    - AC-2.4: Missing/wrong token returns `401`; percent-encoded `%2e%2e` traversal, symlink escape, empty path, and directory return `400`/`403`/`404` without leaking bytes.
    - AC-2.5: `BenchmarkHTTPFSRange` runs cleanly under `go test -bench=BenchmarkHTTPFSRange ./cmd/fs-relay`.

- [x] **T3 — Docs, README example, changelog, and benchmarks**
  - Goal: document the HTTP Range contract, add a sysadmin DuckDB example, record benchmarks, and add the changelog fragment.
  - Files: `SPEC.md`, `ROADMAP.md`, `README.md`, `docs/changelog.d/duckdb-httpfs.md`.
  - Requirements:
    1. Document `GET`/`HEAD /http/{ns}/{path...}`, Bearer auth, `ETag`/`If-Range`/`Cache-Control`, and status codes in `SPEC.md`.
    2. Add a concise DuckDB `httpfs` usage example (`CREATE SECRET ...; SELECT ...`) in `README.md` (sysadmin-facing, no internals).
    3. Move the DuckDB `httpfs` entry to `## Done` in `ROADMAP.md` and record benchmark results (local `BenchmarkHTTPFSRange` plus any available comparison servers from `python`, `nginx`, `httpd`, `lighttpd`).
    4. Add `docs/changelog.d/duckdb-httpfs.md` with a sysadmin-facing bullet under `### Added`.
  - Acceptance:
    - AC-3.1: `SPEC.md`, `ROADMAP.md`, `README.md`, and `docs/changelog.d/duckdb-httpfs.md` are updated and match the code.

- [x] **T4 — Verification, evidence, and Sila closure**
  - Goal: pass all repo gates (including Darwin cross-vet), record Sila memory, write `evidence.md`, and certify the goal.
  - Files: `goals/duckdb-httpfs/evidence.md`, `goals/duckdb-httpfs/plan.md`, `goals/README.md`.
  - Requirements:
    1. Run `just verify`, `just lint`, `just complexity internal/local`, and `just complexity cmd/fs-relay`.
    2. Record at least one Sila `case` (for `os.OpenRoot` + `O_NONBLOCK` confinement) or `memo` and run `sila facts verify`.
    3. Write `goals/duckdb-httpfs/evidence.md` with commands, results, `## Memory Writes`, and a standalone `Verdict: PASS` line.
    4. Check all completed tasks in `plan.md`, commit with `feat(httpfs): ... [goal: duckdb-httpfs]`, certify via `sila goals certify duckdb-httpfs --evidence=goals/duckdb-httpfs/evidence.md`, reconcile via `sila goals`, and confirm `sila goals --json` reports `status: "implemented"`, `verification_status: "verified"`, and `unverified_count: 0`.
  - Acceptance:
    - AC-4.1: `just verify` and `just lint` exit `0`.
    - AC-4.2: Goal is certified and `git status` is clean.

## Order
T1 -> T2 -> T3 -> T4.
