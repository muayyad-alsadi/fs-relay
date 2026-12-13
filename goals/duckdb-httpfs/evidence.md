# Evidence: Add authenticated HTTP Range file serving for DuckDB httpfs

Date: 2026-12-13
Branch: `feat/duckdb-httpfs`
Issue: `muayyad-alsadi/fs-relay#47`

## Verification Commands & Results

1. `just lint` — **PASS** (exit 0; `gating="0"`, `preexisting-worse="0"`).
2. `just verify` — **PASS** (exit 0):
   - `gofmt -l .`: clean
   - `go vet ./...`: clean
   - `go test ./...`: `fs-relay/cmd/fs-relay` PASS (0.494s), `fs-relay/internal/local` PASS (0.080s), all other packages PASS
   - `go test -race ./...`: `fs-relay/cmd/fs-relay` PASS (2.033s), `fs-relay/internal/local` PASS (1.266s), all other packages PASS
   - `just check-darwin`: `GOOS=darwin GOARCH=arm64` and `amd64` `CGO_ENABLED=0 go vet` PASS
3. `just complexity internal/local` and `just complexity cmd/fs-relay` — **PASS** (no new or touched function appears over the ccx 15 bar).
4. `just bench BenchmarkHTTPFSRange ./cmd/fs-relay 3` — **PASS** (13th Gen Intel i7-1365U, Linux amd64):
   - `64KiB`: ~551 µs/op, 104–124 MB/s, ~9.3 KiB/op, 127 allocs/op
   - `1024KiB`: ~1.40 ms/op, 741–755 MB/s, ~9.2 KiB/op, 127 allocs/op (constant heap allocs across 64 KiB and 1 MiB confirm zero-copy `sendfile(2)`).
5. Live DuckDB `httpfs` end-to-end query against `fs-relay`:
   - Generated 100,000-row Parquet file in `data/demo/sample.parquet`.
   - Queried with `CREATE SECRET s1 (TYPE HTTP, BEARER_TOKEN 'duckdb-test-token'); SELECT count(*) AS cnt, max(val) AS mx FROM 'http://127.0.0.1:18089/http/demo/sample.parquet';`
   - Result: `Success = true`, `cnt = 100000`, `mx = 999990`.

## Acceptance Coverage

- `internal/local/local_test.go`: `TestOpenReadOnlyValid` (nested regular file, in-namespace relative symlink) and `TestOpenReadOnlyErrors` (missing/bad namespace, empty/dot path, relative/nested traversal, absolute path, relative/absolute symlink escape, directory `EISDIR`, FIFO `EINVAL` non-blocking, missing file).
- `cmd/fs-relay/httpfs_test.go`: `TestHTTPFSHeadAndRanges` (`HEAD`, `Accept-Ranges`, `Cache-Control`, single range `206`, multi-range `206`, OOB `416`), `TestHTTPFSConditionalAndSymlink` (`ETag`, `If-None-Match` `304`, stale `If-Range` `200`, in-namespace symlink), `TestHTTPFSErrorsAndAuth` (`401` missing/wrong token, `404` missing ns/file/dir, `400` empty path/symlink escape/`%2e%2e` traversal, `405` `POST`).
- Docs updated: `SPEC.md`, `ROADMAP.md`, `README.md`, `docs/changelog.d/duckdb-httpfs.md`.

## Memory Writes

```yaml
schema: sila/memory-writes/v1
prime: "2026-12-13T14:20:00Z"
recalls:
  - query: "OpenReadOnly httpfs ServeContent OpenRoot"
    matches: 0
    id: ret_01a26fd4-e026-7cf3-98d3-c6f677add23d
writes:
  - kind: case
    id: fact_72ada52b
    files:
      - internal/local/path.go
      - cmd/fs-relay/httpfs.go
facts_verify:
  exit_code: 0
  blocks_verified: 44
  new_violations: 0
handoff: hoff_112845df53b2
```

Verdict: PASS
