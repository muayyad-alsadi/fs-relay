# Goal: fs-relay-router phase 1: stateless read-only reverse proxy

## Goal Description

Implement the first phase of `fs-relay-router` (Issue 51, `ROADMAP.md`, and Discussion 41): a stateless reverse proxy with no moving parts that distributes read-only load across multiple `fs-relay` backends holding exact copies of the same read-only files.

`fs-relay-router` operates like a web reverse proxy:

1. **Load distribution across replicas**: Spread client traffic across configured `fs-relay` backends using round-robin or least-inflight selection across healthy backends for `/fs/{ns}`, `/ws/{ns}`, `/raw/{ns}`, and `/http/{ns}/{path...}`.
2. **Read-only enforcement (phase 1)**: Reject mutating FUSE calls (`write`, `create`, `mkdir`, `rmdir`, `unlink`, `rename`, `symlink`, `setattr`, `copyfilerange`, `setlk`, `setlkw`, and write-intent `open`) with `EROFS` (`syscall.EROFS`) at the router so replicas never diverge.
3. **101 upgrade passthrough**: Support HTTP connection hijacking (`101 Switching Protocols`) for `/ws/{ns}` and `/raw/{ns}` so WebSocket RPCs and large-file `splice(2)` streaming work end-to-end through the router.
4. **Session consistency for stateful handles**: Because each `fs-relay` backend assigns process-local inode numbers, file handles (`Fh`), and `readdir` cursors, document and enforce the phase-1 routing boundary cleanly (per-connection backend pinning for `/ws/{ns}` and `/raw/{ns}`, client/session affinity for `/fs/{ns}` POST mounts or documented stateless `/http/{ns}/{path...}` per-request distribution) so a client never sends one backend's `Ino`, `Fh`, or `Cursor` to a different backend.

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
| Packaging (5-package rule) | Subcommand `fs-relay router -listen :8080 -backend http://node1:8080 -backend http://node2:8080` inside `cmd/fs-relay` (dispatched via `dispatchCLI`) | Preserves the 5-package invariant in `AGENTS.md` and reuses the existing release binary and self-updater. Adding a sixth package (`cmd/fs-relay-router`) requires updating `AGENTS.md` |
| Backend selection | Round-robin (or least-inflight) over configured backend URLs with passive/active health tracking | Keeps the router stateless with no external coordinator or moving parts |
| Read-only rejection | Inspect FlatBuffers RPC method on `/fs/{ns}` and `/ws/{ns}`, plus raw opcodes on `/raw/{ns}` (`rawWrite`), and return wire `EROFS` without forwarding mutations to any backend | Guarantees replicas never diverge even if a mount omits `-ro` |
| Handle / inode affinity | Pin each `/ws/{ns}` and `/raw/{ns}` connection to one backend; for `-post` mounts on `/fs/{ns}`, bind by client/session or pin a mount's `/fs` + `/raw` pair to the same backend; `/http/{ns}/{path...}` distributes per request | `internal/local.Tree` allocates process-local `Ino`, `Fh`, and `Cursor` IDs; cross-backend `Fh`/`Ino`/`Cursor` calls would fail with `ENOENT`/`EBADF`/`EINVAL` |
| Auth token handling | Router validates client `Authorization: Bearer` token (when configured) and forwards backend auth header cleanly | Matches `withToken` semantics in `cmd/fs-relay/token.go` |

## Out of Scope (Phase 1)

- Sharding, write replication, conflict resolution, or distributed locking across backends (later phases of `fs-relay-router`).
- Dynamic service discovery (mDNS/Avahi is a separate roadmap item).
- Modifying the wire format or breaking `fs-relay-bind` compatibility.

## Files to Touch

- cmd/fs-relay/main.go
- cmd/fs-relay/update.go
- cmd/fs-relay/cli.go
- cmd/fs-relay/router.go
- cmd/fs-relay/router_test.go
- SPEC.md
- ROADMAP.md
- README.md
- docs/changelog.d/fs-relay-router.md

## Acceptance Criteria

| # | Criterion | Task | Proof |
|---|-----------|------|-------|
| A1 | `fs-relay router` accepts `-listen`, repeatable `-backend` URLs, and token flags, validates inputs at startup, and serves `/fs/{ns}`, `/ws/{ns}`, `/raw/{ns}`, and `/http/{ns}/{path...}` | T1, T2 | Unit tests in `cmd/fs-relay/router_test.go` |
| A2 | Two `httptest` (or local TCP) `fs-relay` backends behind the router serve `lookup`, `getattr`, `readdir`, `read`, `/raw/{ns}`, and `/http/{ns}/{path...}` reads, distributing load across both backends | T2, T4 | Table-driven integration tests in `cmd/fs-relay/router_test.go` |
| A3 | Any mutating call (`write`, `create`, `mkdir`, `rmdir`, `unlink`, `rename`, `symlink`, `setattr`, `copyfilerange`, `setlk`, `setlkw`, write-flag `open`, raw write) returns `EROFS` without mutating either backend | T2, T4 | Table-driven rejection tests in `cmd/fs-relay/router_test.go` |
| A4 | `/ws/{ns}` and `/raw/{ns}` `101 Switching Protocols` upgrades stream end-to-end through the router without breaking framing or `Fsr-Raw-Min`/`Fsr-Raw-Max` headers | T3, T4 | Upgrade + streaming tests in `cmd/fs-relay/router_test.go` |
| A5 | `SPEC.md`, `ROADMAP.md`, `README.md`, and `docs/changelog.d/fs-relay-router.md` document `fs-relay router` phase 1 | T5 | Doc review |
| A6 | `just verify`, `just lint`, and `just complexity cmd/fs-relay` pass (including `go test -race ./...`) | T6 | Exit 0 |

## References

- **GitHub Issue**: [muayyad-alsadi/fs-relay#51](https://github.com/muayyad-alsadi/fs-relay/issues/51)
- **GitHub Discussion**: [muayyad-alsadi/fs-relay#41](https://github.com/muayyad-alsadi/fs-relay/discussions/41)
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
