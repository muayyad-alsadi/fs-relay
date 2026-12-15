# Facts: fs-relay-router phase 1: stateless read-only reverse proxy

Verified 2026-12-14 on Linux at `8b466e7` (re-verified against current tree) with ripwire and direct file reads.

## Server Routes & Entrypoints

| Route / Entrypoint | Where | Behavior |
|---|---|---|
| `GET /{$}` | `cmd/fs-relay/serve.go:24` | Welcome page (unauthenticated) |
| `POST /fs/{ns}` | `cmd/fs-relay/serve.go:25-27,41-72` | FlatBuffers RPC POST (`application/x-flatbuffers`, bounded by `wire.MaxBody`) and long-poll `join` |
| `GET /ws/{ns}` | `cmd/fs-relay/serve.go:28-30`, `cmd/fs-relay/ws.go:17` | WebSocket upgrade (`101 Switching Protocols`) carrying framed FlatBuffers requests, replies, and cache eviction events |
| `GET /raw/{ns}` | `cmd/fs-relay/serve.go:31-33`, `cmd/fs-relay/raw.go:88-127` | Raw TCP hijack (`101 Switching Protocols`, `Upgrade: wire.RawProtocol`, headers `Fsr-Raw-Min` and `Fsr-Raw-Max`) for zero-copy read/write by `Fh` |
| `GET /http/{ns}/{path...}` | `cmd/fs-relay/serve.go:34-36`, `cmd/fs-relay/httpfs.go` | Read-only HTTP file and byte-range streaming (stateless per request; `HEAD` supported by `ServeMux`) |
| `dispatchCLI` / `subcommand` | `cmd/fs-relay/update.go:33-80`, `cmd/fs-relay/main.go:23` | `subcommand` rejects extra args for `update`, `version`, `help`; `router` MUST accept trailing flags (`args[1:]`) and dispatch before `run()` |
| `withToken` / `readTokenFile` | `cmd/fs-relay/token.go`, `cmd/fs-relay/serve.go:37` | Wraps `ServeMux` with `Authorization: Bearer` validation; skips `GET /{$}`. `readTokenFile` enforces regular file and `0600` permissions |
| Server-signed client IDs | `cmd/fs-relay/hub.go:71-81`, `cmd/fs-relay/id.go:33-49`, `cmd/fs-relay/ws.go:40-51`, `cmd/fs-relay/join.go:13-35` | Server mints UUIDv7, signs `<id>.<sig>` with HMAC-SHA256, and sends it as first hello frame on `/ws/{ns}` and `/fs/{ns}` (`join`). Client stores it in `Socket` / `Client` |

## Wire Methods & Flags (Read-Only Allowlist)

Defined in `internal/wire/wire.go:64-97` and `internal/wire/flags.go`:

- **Read-only allowlist (safe to forward)**:
  - `lookup`, `resolve`, `getattr`, `statfs`, `read`, `reads`, `readdirs`, `flush`, `release`, `opendir`, `readdir`, `releasedir`, `readlink`, `join`, `getlk`.
  - `open` ONLY when `flags & (wire.OpenAccMode | wire.OpenCreate | wire.OpenTrunc | wire.OpenAppend) == 0` (wire flags are always Linux values on every platform; MUST NOT compare against host `syscall.O_*`).
  - `access` ONLY when `mask & 0x2 == 0` (`W_OK` write check MUST return `EROFS`).
- **Denied (must return `syscall.EROFS` without forwarding)**:
  - `write`, `create`, `mkdir`, `rmdir`, `unlink`, `rename`, `symlink`, `setattr`, `copyfilerange`, `setlk`, `setlkw`, `fsync`.
  - `open` with any write/create/truncate/append bit set.
  - `access` with `W_OK` (`0x2`) set.
  - Raw socket requests on `/raw/{ns}` with `Op == wire.RawWrite`.
  - Any unknown/future wire method (default-deny allowlist prevents silent mutation leaks).

## Key Technical Traps

1. **No long-lived stickiness; server-controlled short-window pairing for `/ws` + `/raw` (`docs/routing-affinity.md`)**:
   - `internal/local/tree.go` assigns sequential in-process `Ino`, `Fh`, and `dirCursor` tokens.
   - `cmd/fs-relay-bind/main.go:154-162` opens ONE `/ws/{ns}` (or `/fs/{ns}`) session and up to 8 `/raw/{ns}` TCP sockets (`rawConns = 8` in `internal/client/raw.go:21`).
   - Currently `internal/client/raw.go:264` does NOT send the server-signed client ID on `/raw/{ns}`.
   - We own both client and server and MUST NOT use long-lived IP/session stickiness (see `docs/routing-affinity.md`).
   - **Fix**:
     - Router chooses the backend per new `/ws/{ns}` or `/fs/{ns}` (`join`) flow using round-robin / least-inflight (never client-chosen).
     - Router tracks a short-window half-flow entry (default TTL e.g. `5s`) binding the server-signed client ID to that backend, enforced by a fixed per-client half-flow budget (`429 Too Many Requests` if exceeded).
     - `internal/client/raw.go` and `cmd/fs-relay-bind/main.go` send the server-signed client ID on `/raw/{ns}` (`Fsr-Client` header). The router verifies the signature and pairs `/raw/{ns}` to the backend chosen by the router, completing/freeing the half-flow slot.
     - If an older client omits `Fsr-Client` on `/raw/{ns}` behind a multi-backend router, return `501 Not Implemented` so `fs-relay-bind` safely falls back to its main connection (`cmd/fs-relay-bind/main.go:173-180`).
     - Keep `/http/{ns}/{path...}` per-request round-robin / least-inflight with zero affinity.
2. **`httputil.ReverseProxy` cannot inspect `/ws/{ns}` or `/raw/{ns}` payloads**:
   - `httputil.ReverseProxy` treats `101 Switching Protocols` streams as opaque bytes and cannot block mutating frames.
   - **Fix for `/ws/{ns}`**: Accept client WebSocket (`github.com/coder/websocket`, already in `cmd/fs-relay/ws.go`) and dial upstream WebSocket to the router-chosen backend. Inspect the first backend hello frame to record the server-signed client ID binding, decode each client frame with `wire.DecodeRequestBuffer`, return `wire.MarshalReplyError(req.ID, EROFS)` on denied calls, and forward allowed frames and backend pushes/replies transparently. Remove the binding immediately when the WebSocket closes.
   - **Fix for `/raw/{ns}`**: Hijack client TCP connection and dial upstream `/raw/{ns}` on the matched backend, forwarding `Fsr-Raw-Min` and `Fsr-Raw-Max` in the `101` response. Loop over 40-byte `wire.RawRequest` headers (`wire.ParseRawRequest`): on `wire.RawWrite`, drain `req.Length` payload bytes (`io.CopyN(io.Discard, ...)`) so framing stays synchronized, then reply with 16-byte `wire.RawReply{Errno: wire.ErrnoToWire(syscall.EROFS), Length: 0}`. On `wire.RawRead`, forward header and stream the 16-byte reply + `rep.Length` bytes back.
3. **Router token vs backend token**:
   - Backends require `Authorization: Bearer <token>` on all routes except `GET /{$}`.
   - If the router auto-generated a random token and forwarded it to backends, every backend would return `401 Unauthorized`.
   - **Fix**: Support `-token` / `-token-file` (client auth) and `-backend-token` / `-backend-token-file` (upstream auth, defaulting to the client token when set). Require explicit token config at startup.
4. **Wire error format**:
   - On `/fs/{ns}`, filesystem errors return HTTP `200 OK` with `Content-Type: application/x-flatbuffers` and `wire.MarshalCallError(wire.Error{Code: wire.ErrnoToWire(syscall.EROFS), Message: syscall.EROFS.Error()})` (`cmd/fs-relay/serve.go:137-146`), NOT HTTP 403/405.
   - On `/ws/{ns}`, filesystem errors return a framed reply carrying `wire.MarshalReplyError(req.ID, ...)` (`cmd/fs-relay/ws.go:138`).
   - On `/raw/{ns}`, errors return a 16-byte `wire.RawReply` with `Errno = wire.ErrnoToWire(syscall.EROFS)` and `Length = 0`.
   - Half-flow budget exhaustion returns HTTP `429 Too Many Requests`.
5. **Five-package constraint & complexity bar**:
   - `AGENTS.md` forbids adding a sixth Go package. Putting the router in `cmd/fs-relay/` (`router.go`, `router_pool.go`, `router_stream.go`, `router_test.go`) satisfies the 5-package rule and keeps per-function complexity below the `just lint` / `just complexity cmd/fs-relay` bar.

## Architectural Invariants & Constraints

- Five packages only (`cmd/fs-relay`, `cmd/fs-relay-bind`, `internal/wire`, `internal/local`, `internal/client`).
- Standard library first; no new dependencies without user approval (`github.com/coder/websocket` is already imported by `cmd/fs-relay`).
- Run all Go/lint/verify steps through `just` (`just verify`, `just lint`, `just complexity cmd/fs-relay`).
- Table-driven unit tests with `t.Helper()` and `t.TempDir()`. No `time.Sleep` (inject clock for health cooldown and half-flow TTL tests).
- Note: `macos-server` is a pending goal that also touches `cmd/fs-relay/main.go`, `cmd/fs-relay/update.go`, `SPEC.md`, `ROADMAP.md`, and `README.md`. Coordinate doc/CLI merges cleanly if both run concurrently.

## File & Interface Contracts

- `cmd/fs-relay/main.go`
- `cmd/fs-relay/update.go`
- `cmd/fs-relay/cli.go`
- `cmd/fs-relay/router.go`
- `cmd/fs-relay/router_pool.go`
- `cmd/fs-relay/router_stream.go`
- `cmd/fs-relay/router_test.go`
- `internal/client/raw.go`
- `internal/client/ws.go`
- `internal/client/client.go`
- `cmd/fs-relay-bind/main.go`
- `docs/routing-affinity.md`
- `SPEC.md`
- `ROADMAP.md`
- `README.md`
- `docs/changelog.d/fs-relay-router.md`

## Git Pin Points
- goal created: `8b466e7`
- goal first verification passed: `0751175`
- goal last verification passed: `0751175`
