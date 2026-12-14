# Facts: fs-relay-router phase 1: stateless read-only reverse proxy

Verified 2026-12-14 on Linux at `8b466e7` with ripwire and direct file reads.

## Server Routes & Entrypoints

| Route / Entrypoint | Where | Behavior |
|---|---|---|
| `GET /{$}` | `cmd/fs-relay/serve.go:24` | Welcome page |
| `POST /fs/{ns}` | `cmd/fs-relay/serve.go:25-27,41-72` | FlatBuffers RPC POST (`application/x-flatbuffers`, bounded by `wire.MaxBody`) and long-poll `join` |
| `GET /ws/{ns}` | `cmd/fs-relay/serve.go:28-30`, `cmd/fs-relay/ws.go:17` | WebSocket upgrade (`101 Switching Protocols`) carrying framed FlatBuffers requests, replies, and cache eviction events |
| `GET /raw/{ns}` | `cmd/fs-relay/serve.go:31-33`, `cmd/fs-relay/raw.go:88-127` | Raw TCP hijack (`101 Switching Protocols`, `Upgrade: wire.RawProtocol`, headers `Fsr-Raw-Min` and `Fsr-Raw-Max`) for zero-copy read/write by `Fh` |
| `GET /http/{ns}/{path...}` | `cmd/fs-relay/serve.go:34-36`, `cmd/fs-relay/httpfs.go` | Read-only HTTP file and byte-range streaming (stateless per request) |
| `dispatchCLI` | `cmd/fs-relay/update.go:47`, `cmd/fs-relay/main.go:23` | Dispatches subcommands (`update`, `version`, `help`) before default `run()`; natural hook for `fs-relay router` |
| `withToken` | `cmd/fs-relay/token.go`, `cmd/fs-relay/serve.go:37` | Wraps the `ServeMux` with `Authorization: Bearer` validation |

## Wire Methods (Read-Only vs Mutating)

Defined in `internal/wire/wire.go:64-97`:

- **Read-only / safe methods**: `lookup`, `resolve`, `getattr`, `access`, `statfs`, `open` (read-only flags only), `read`, `reads`, `readdirs`, `flush`, `fsync` (or reject `fsync` if strict), `release`, `opendir`, `readdir`, `releasedir`, `readlink`, `join`, `getlk`.
- **Mutating methods (must return `syscall.EROFS`)**: `write`, `create`, `mkdir`, `rmdir`, `unlink`, `rename`, `symlink`, `setattr`, `copyfilerange`, `setlk`, `setlkw`, plus `open` with write/create/truncate flags (`O_WRONLY`, `O_RDWR`, `O_CREAT`, `O_TRUNC`, `O_APPEND`), and raw-socket write requests on `/raw/{ns}`.

## Key Technical Traps

1. **Process-local `Ino`, `Fh`, and `Cursor` state**:
   - In `internal/local/tree.go:20-59`, `Tree` assigns sequential in-process `Ino` (`names.next`), `Fh` (`nextFH`), and `dirCursor` tokens (`cursors`).
   - Two independent `fs-relay` backends holding identical files will NOT assign the same `Ino`, `Fh`, or `Cursor` if paths are walked in different orders.
   - Therefore, a single FUSE mount's `/fs/{ns}`, `/ws/{ns}`, and `/raw/{ns}` calls MUST stay on a consistent backend (or the router must pin per mount/client session), while multiple mounts and stateless `/http/{ns}/{path...}` requests distribute across all backends.
2. **HTTP 101 Hijacking & `httputil.ReverseProxy`**:
   - `/raw/{ns}` uses a custom `Upgrade: fs-relay-raw-1` protocol with `Fsr-Raw-Min` and `Fsr-Raw-Max` response headers (`cmd/fs-relay/raw.go:121`).
   - Go's `httputil.ReverseProxy` handles `101 Switching Protocols` upgrades, or the router can hijack directly and `io.Copy` bidirectionally when inspecting raw opcodes to reject raw writes with `EROFS`.
3. **Wire error format**:
   - On `/fs/{ns}`, filesystem errors return HTTP `200 OK` with `wire.MarshalCallError(wire.Error{Code: wire.ErrnoToWire(syscall.EROFS), Message: syscall.EROFS.Error()})` (`cmd/fs-relay/serve.go:137-146`), NOT HTTP 403/405.
   - On `/ws/{ns}`, filesystem errors return a framed reply carrying the same `wire.Error` (`cmd/fs-relay/ws.go:138`).
4. **Five-package constraint**:
   - `AGENTS.md` forbids adding a sixth Go package. Putting the router in `cmd/fs-relay/router.go` via `fs-relay router` satisfies this rule without changing the package map.

## Architectural Invariants & Constraints

- Five packages only (`cmd/fs-relay`, `cmd/fs-relay-bind`, `internal/wire`, `internal/local`, `internal/client`).
- Standard library first; no new dependencies without user approval.
- Run all Go/lint/verify steps through `just` (`just verify`, `just lint`, `just complexity cmd/fs-relay`).
- Table-driven unit tests with `t.Helper()` and `t.TempDir()`. No `time.Sleep`.
- Note: `macos-server` is currently a pending goal that also touches `cmd/fs-relay/main.go`, `cmd/fs-relay/update.go`, `SPEC.md`, `ROADMAP.md`, and `README.md`. Coordinate doc/CLI merges cleanly if both run concurrently.

## File & Interface Contracts

- `cmd/fs-relay/main.go`
- `cmd/fs-relay/update.go`
- `cmd/fs-relay/cli.go`
- `cmd/fs-relay/router.go`
- `cmd/fs-relay/router_test.go`
- `SPEC.md`
- `ROADMAP.md`
- `README.md`
- `docs/changelog.d/fs-relay-router.md`

## Git Pin Points

- goal created: `8b466e7`
