# Goal: fs-relay-router phase 1: stateless read-only reverse proxy

## Goal Description

Implement the first phase of `fs-relay-router` (Issue 51, `ROADMAP.md`, and Discussion 41): a reverse proxy with no external coordinator that distributes read-only load across multiple `fs-relay` backends holding exact copies of the same read-only files, following the server-controlled, short-window affinity rules in [`docs/routing-affinity.md`](../../docs/routing-affinity.md).

`fs-relay-router` operates like a web reverse proxy:

1. **Load distribution with no long-lived stickiness**: Spread traffic across healthy backends using round-robin / least-inflight selection (with automatic retry on transport failure for stateless `GET`/`HEAD /http/{ns}/{path...}`). Never pin a client or IP for its lifetime; new connections and reconnects rebalance freely.
2. **Server-controlled, correctness-only short-window affinity & half-flow budget**: When two requests must land on the same backend for correctness (such as pairing `/raw/{ns}` with the backend serving a mount's `/ws/{ns}` or `/fs/{ns}` handles), the router — never the client — controls the backend choice using the existing server-signed client ID (`<id>.<sig>`). Pending half-flows expire after a short window (e.g. `5s`) and are bounded by a fixed per-client budget; exceeding the budget returns `429 Too Many Requests`. Well-behaving clients complete flows immediately and never see `429`.
3. **Allowlist read-only enforcement (phase 1)**: Inspect every FUSE call on `/fs/{ns}` and `/ws/{ns}` and every frame header on `/raw/{ns}`. Forward only safe read-only operations. Reject mutating methods (`write`, `create`, `mkdir`, `rmdir`, `unlink`, `rename`, `symlink`, `setattr`, `copyfilerange`, `setlk`, `setlkw`, `fsync`), write-intent `open` (checked via platform-independent `wire.Open*` bits), `access` with `W_OK`, unknown methods, and `wire.RawWrite` with wire `EROFS` without forwarding to any backend.
4. **Inspected 101 upgrade passthrough**: Proxy `/ws/{ns}` (terminating and dialing WebSockets to inspect frames while forwarding replies and pushes) and `/raw/{ns}` (hijacking TCP, verifying the server-signed `Fsr-Client` header, forwarding `Fsr-Raw-Min`/`Fsr-Raw-Max`, and draining `RawWrite` payload bytes on `EROFS` so connection framing stays intact).
5. **Operational readiness (low-effort, low-risk phase 1 scope)**:
   - Separate client and backend tokens (`-token`/`-token-file` and optional `-backend-token`/`-backend-token-file`).
   - Passive health tracking with configurable `-health-cooldown` (default `5s`, fail-open if all backends are in cooldown) and `-backend-timeout` (default `10s`).
   - Unauthenticated `GET /healthz` probe (`200 OK` when at least one backend is healthy, `503 Service Unavailable` when all are in cooldown) and `GET /{$}` router welcome page.
   - Graceful shutdown on `SIGINT`/`SIGTERM` closing active hijacked `/raw/{ns}` and HTTP connections cleanly.

## Dependencies & Execution Order

- **Mode**: Independent (disjoint, parallelizable)
- **Depends On**: none
- **Sequence**: 11
- **Shape**: ship
- **Tier**: roadmap
- **Memory Protocol**: required

## Decisions to Confirm / Fix Before Dispatch

| Decision | Default Proposal | Reason |
|----------|------------------|--------|
| Packaging (5-package rule) | Subcommand `fs-relay router -listen :8080 -backend http://node1:8080 -backend http://node2:8080` inside `cmd/fs-relay` (`router.go`, `router_pool.go`, `router_stream.go`) | Preserves the 5-package invariant in `AGENTS.md`, reuses the release binary and self-updater, and keeps function complexity under the `just lint` bar |
| Routing & affinity (`docs/routing-affinity.md`) | No long-lived IP/session stickiness. Router picks backend round-robin / least-inflight per new flow; pairs `/raw/{ns}` using the server-signed `Fsr-Client` header against a server-controlled binding with short half-flow TTL (`-half-flow-ttl`, default `5s`) and fixed per-client budget (`429` if exceeded) | Prevents client-chosen backend DoS, distributes multiple mounts from the same IP across backends, and guarantees `Fh`/`Ino` correctness only where required |
| Client protocol adjustment | `internal/client/raw.go` and `cmd/fs-relay-bind/main.go` send the server-signed client ID in `Fsr-Client` on `/raw/{ns}` upgrades; multi-backend router returns `501` if missing so older clients fall back to `/ws/{ns}` safely | We own both client and server; eliminates IP stickiness and prevents silent cross-backend `Fh` mismatch |
| Read-only guard | Default-deny allowlist of safe wire methods, platform-independent `wire.Open*` flag check, `access(W_OK)` rejection, and `fsync` rejection — all returning wire `EROFS` | Prevents silent write leaks on future wire methods, matches POSIX `test -w` behavior, and avoids Linux/macOS `O_*` constant mismatch |
| 101 inspection | Terminate/dial WebSocket for `/ws/{ns}`; hijack/dial raw TCP for `/raw/{ns}` with payload drain on rejected `RawWrite` | `httputil.ReverseProxy` cannot inspect upgraded frames; draining `RawWrite` bytes keeps the raw socket usable for subsequent reads |
| Auth token handling | `-token`/`-token-file` validates client `Authorization: Bearer`; optional `-backend-token`/`-backend-token-file` rewrites upstream header (defaults to client token); reject missing token config unless backend token is set | Prevents auto-generated router tokens from causing `401` on backends and lets admins separate client and backend secrets |
| Health & probes | Passive health tracking on dial/transport errors with `-health-cooldown` (default `5s`, injectable clock) and fail-open when all backends are down; `GET /healthz` returns `200` or `503` | Zero background goroutines, deterministic tests with no `time.Sleep`, and standard load-balancer / systemd readiness probing |

## Out of Scope (Phase 1)

- Sharding, write replication, conflict resolution, or distributed locking across backends (later phases of `fs-relay-router`).
- Dynamic service discovery (mDNS/Avahi is a separate roadmap item).
- Active background health-check polling loops or per-backend distinct tokens.
- TLS termination on the router (place Caddy or nginx in front, as with `fs-relay`).

## Files to Touch

- cmd/fs-relay/main.go
- cmd/fs-relay/update.go
- cmd/fs-relay/cli.go
- cmd/fs-relay/router.go
- cmd/fs-relay/router_pool.go
- cmd/fs-relay/router_stream.go
- cmd/fs-relay/router_test.go
- internal/client/raw.go
- internal/client/ws.go
- internal/client/client.go
- cmd/fs-relay-bind/main.go
- docs/routing-affinity.md
- SPEC.md
- ROADMAP.md
- README.md
- docs/changelog.d/fs-relay-router.md

## Acceptance Criteria

| # | Criterion | Task | Proof |
|---|-----------|------|-------|
| A1 | `fs-relay router` accepts `-listen`, repeatable `-backend`, `-token`/`-token-file`, `-backend-token`/`-backend-token-file`, `-health-cooldown`, `-backend-timeout`, and `-half-flow-ttl`, validates inputs at startup, and serves `/`, `/healthz`, `/fs/{ns}`, `/ws/{ns}`, `/raw/{ns}`, and `/http/{ns}/{path...}` | T1, T2 | Unit tests in `cmd/fs-relay/router_test.go` |
| A2 | Two `httptest` (or local TCP) `fs-relay` backends behind the router distribute `/http/{ns}/{path...}` per request and distribute separate `/ws/{ns}` / `/fs/{ns}` mounts even from the same client IP (`127.0.0.1`), while pairing each mount's `/raw/{ns}` (`Fsr-Client`) to the exact backend chosen by the router | T2, T3, T4, T5 | Table-driven integration tests in `cmd/fs-relay/router_test.go` |
| A3 | Half-flow safeguards enforce a short continuation window and fixed per-client budget: uncompleted half-flows expire after the window, exceeding the budget returns `429 Too Many Requests`, completing a flow frees the budget slot, and a missing/forged `Fsr-Client` on multi-backend `/raw/{ns}` is refused (`501`/`400`) | T2, T4, T5 | Table-driven half-flow and `429` tests with injected clock in `cmd/fs-relay/router_test.go` |
| A4 | Every denied call (`write`, `create`, `mkdir`, `rmdir`, `unlink`, `rename`, `symlink`, `setattr`, `copyfilerange`, `setlk`, `setlkw`, `fsync`, write-flag `open`, `access` with `W_OK`, unknown method, and `RawWrite`) returns wire `EROFS` without mutating either backend; on `/ws/{ns}` and `/raw/{ns}`, a subsequent read on the same connection succeeds | T3, T4, T5 | Table-driven rejection and framing tests in `cmd/fs-relay/router_test.go` |
| A5 | `/ws/{ns}` and `/raw/{ns}` `101 Switching Protocols` upgrades stream end-to-end preserving `Fsr-Raw-Min`/`Fsr-Raw-Max`, separate `-token` vs `-backend-token` rewrites upstream `Authorization`, and passive failover retries `/http` + updates `GET /healthz` (`200`/`503`) | T2, T3, T4, T5 | Upgrade, auth, failover, and `/healthz` tests in `cmd/fs-relay/router_test.go` |
| A6 | `docs/routing-affinity.md`, `SPEC.md`, `ROADMAP.md`, `README.md`, and `docs/changelog.d/fs-relay-router.md` document `fs-relay router` phase 1 and the server-controlled half-flow rules | T6 | Doc review |
| A7 | `just verify`, `just lint`, and `just complexity` on touched packages pass (including `go test -race ./...`) | T7 | Exit 0 |

## References

- **GitHub Issue**: [muayyad-alsadi/fs-relay#51](https://github.com/muayyad-alsadi/fs-relay/issues/51)
- **GitHub Discussion**: [muayyad-alsadi/fs-relay#41](https://github.com/muayyad-alsadi/fs-relay/discussions/41)
- **Routing & Affinity Protocol Rules**: [`docs/routing-affinity.md`](../../docs/routing-affinity.md)
- **Shared Understanding & Fact Sheet**: [`goals/fs-relay-router/facts.md`](facts.md)
- **Execution Plan**: [`goals/fs-relay-router/plan.md`](plan.md)
- **Roadmap**: [`ROADMAP.md`](../../ROADMAP.md)

## Memory Plan

- **Prime**: run `sila prime` (CLI) or `prime_context` (MCP) at task start and record the briefing timestamp.
- **Recall**: run `sila recall "<symptom or design question>"` before implementation; record each query and match count.
- **Writes**: record at least one `memo`, `lesson`, or `case` grounded to a file in this goal; use a `case` when the goal introduces a reusable mechanism.
- **Facts**: run `sila facts verify` before certification and record the exit code and violation delta.
- **Handoff**: run `sila handoff "<summary>" --open="..."` at session end and record the handoff ID.
- **Evidence**: embed a `sila/memory-writes/v1` block under `## Memory Writes`, per `memory-protocol-goal-contract`.

## Done Condition

1. All tasks in `plan.md` are checked (`- [x]`); unchecked tasks block the `implemented` transition.
2. Implementation is committed with `(goals/fs-relay-router/goal.md)` or `[goal: fs-relay-router]` attribution under a `feat:`, `fix:`, `refactor:`, `perf:`, or `chore:` prefix.
3. Goal is certified (`goals/fs-relay-router/certification.json` with `verified: true` or a signed `audit-receipt.json`) and any markdown evidence contains an explicit standalone `Verdict: PASS` declaration.
4. `sila goals --json` reports `status: "implemented"`, `verification_status: "verified"`, and `unverified_count: 0` for delivered goals, with a clean `git status`.
