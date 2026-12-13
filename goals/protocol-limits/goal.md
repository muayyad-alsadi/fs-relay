# Goal: Address protocol and cache limits ahead of time

## Goal Description

Address the open limits in `ROADMAP.md` ("Limits to revisit") and
`docs/limits.md` (L2, L3, L4, L8, L13, and L14) with ahead-of-time
planning instead of crashing, stalling, or failing after the fact.

Two principles guide every change in this goal:

1. **Server responses are not a risk; client-driven server work is.** The
   mount trusts its server, so the server does not threaten the mount with
   a large reply (`MaxReply` only stops corrupt lengths). The risk runs
   the other way: one server serves many mounts, so a client request must
   not force the server to allocate unbounded memory or leak file
   descriptors. `MaxBody` on incoming requests (L6) stays.
2. **Plan ahead of time with cursors and budgets.** Never fail a valid
   large directory or batch with an error after the fact. Use cursor-based
   pagination (`Cursor` / `Next`) for `readdir` (L3), enforce a batch
   budget on `readdirs` (L2), ensure the mount event queue never blocks
   the reader and stays bounded on bursts (L4), evict mount cache entries
   in LRU order when full (L14), budget `reads` by bytes rather than a
   small count of 32 (L8), and align `MaxNamespace` with the 255-byte
   filesystem name limit (L13).

We own both the server and the mount client, and ship them together. No
backward compatibility is kept for older wire layouts.

## Dependencies & Execution Order

- **Mode**: Independent (disjoint, parallelizable)
- **Depends On**: none
- **Sequence**: 10
- **Shape**: ship
- **Tier**: roadmap
- **Memory Protocol**: required

## Decisions fixed before dispatch

| Decision | Value | Reason |
|----------|-------|--------|
| Risk direction | Guard the server against client-driven memory and fd growth. Do not cap trusted server replies below `MaxReply` | One server serves many mounts; the mount trusts its server. Keep L6 (`MaxBody`) on requests |
| L3 `readdir` pagination | Cursor-based pagination (`Cursor` in `Params`, `Next` in `Result`), using incremental `f.Readdir(n)` on the server with a bounded page budget (entries and bytes). Hold `t.op.RLock()` per page, not across pages | Reading all entries (`Readdir(-1)`) and sorting in memory would defeat the memory bound on a 10M-entry directory. Incremental `Readdir(n)` uses O(page) server memory and does not starve writes |
| L3 small-directory fast path | Peek 1 extra entry at the page boundary (or read `pageLimit + 1`). When a directory fits in one page (including exact boundary size), close the fd at once and return `Next == ""` with zero server cursor state | Keeps 1 RTT and zero extra server state for normal directories, including directories of exact page size |
| L3 cursor lifecycle and isolation | Multi-page cursors live in a bounded per-tree table with a hard cap, an idle TTL, and cleanup on final page, explicit `releasedir` with `Cursor`, and client disconnect. Bind each cursor to `(namespace, inode, client)` with an opaque token. Return `ESTALE` on expired cursor and `EINVAL` on malformed/mismatched cursor | Prevents fd leaks on slow/abandoned reads (`ls \| head`) and stops cross-namespace or cross-inode cursor misuse |
| L3 mount memory and prefetch | `dirHandle` keeps only the current page's entries and attrs (O(page) memory on the mount too); `Lookup` for older names falls back to `d.parent.Lookup`. `Releasedir` closes any active server cursor (`d.next != ""`). Run speculative `prefetch`/`prefetchDirs` only on single-page dirs (`Next == ""`) | Prevents O(N) mount RAM growth and avoids speculative prefetch storms during giant `ls`/`find` walks |
| L2 `readdirs` batching | Pass the remaining entry and byte budget into `f.Readdir(remaining + 1)` so an oversized child dir aborts in O(remaining), never O(N). Omit any child dir that does not fit completely | `readdirs` is a prefetch optimization. Never allocate O(N) on a huge child dir, never cache partial dirs, and let the mount read skipped dirs via paged `readdir` |
| L4 mount event queue | First write a stress test with >32 concurrent evictions during active reads. Decouple the WS and join readers from `kernel.loop` with a non-blocking coalescing queue that deduplicates `(Parent, Name)` and collapses to a single resync (`wire.Change{}`) if a cap (e.g. 4,096) is reached. Stop the pump goroutine cleanly on `Close()`/`ctx.Done()` | Reader never blocks (no deadlock), memory stays bounded even if `kernel.loop` stalls, and resync recovers safely |
| L14 mount caches | Add LRU eviction to `body` (`maxHeld` 64 MiB, cleaning `k.who` on eviction) and `dirs` (`maxDirs` 8,192 plus a total dir-entry budget) in `cmd/fs-relay-bind/cache.go` | Today full caches freeze forever, `k.dirs` has no entry/byte bound, and `k.who` would leak if not cleaned on eviction |
| L8 `reads` batching | Decouple `MaxPathVector = 128` from `MaxReads` (preserving L5). Raise the `reads` inode cap (e.g. 256) so tiny files pack up to `MaxWrite` (1 MiB) bytes per call instead of stopping at 32 tiny files | Low effort, low risk, fewer round trips on directories of tiny files; server still bounds request size and breaks at `MaxWrite` |
| L13 `MaxNamespace` | Raise `MaxNamespace` from 64 to 255 in `internal/wire/wire.go` | Low effort, low risk; matches POSIX and APFS `NAME_MAX` (255 bytes) |
| L6, L9–L12, L15 | Keep unchanged (`MaxBody` on requests, FUSE/uint32/pipe limits, 512 B error snippet) | Already planned or correct per `docs/limits.md` |
| Package layout | Stay within the five existing packages. No sixth package | Required by `AGENTS.md` |

## Out of scope

- Server-side `pubQueue` (L7) redesign: already safe after reconnect
  resync.
- Changing FUSE, `uint32`, or pipe-size limits (L9–L12) or the 512-byte
  error snippet (L15).

## Files to Touch

- internal/wire/fsrelay.fbs
- internal/wire/fsrelay_generated.go
- internal/wire/wire.go
- internal/wire/fb.go
- internal/wire/wire_test.go
- internal/local/dir.go
- internal/local/file.go
- internal/local/tree.go
- internal/local/local_test.go
- internal/client/client.go
- internal/client/ws.go
- internal/client/join.go
- internal/client/client_test.go
- cmd/fs-relay/listing_test.go
- cmd/fs-relay-bind/handle.go
- cmd/fs-relay-bind/prefetch.go
- cmd/fs-relay-bind/cache.go
- cmd/fs-relay-bind/cache_test.go
- SPEC.md
- ROADMAP.md
- docs/limits.md
- docs/changelog.d/protocol-limits.md

## Acceptance Criteria

| # | Criterion | Task | Proof |
|---|-----------|------|-------|
| A1 | `readdir` paginates with `Cursor` and `Next`; small and exact-page dirs finish in 1 call with `Next == ""` and zero server cursor state | T1, T2 | table tests in `internal/wire` and `internal/local` |
| A2 | A multi-page directory streams all entries with O(page) memory on both server and mount, zero duplicates or drops, and closes its cursor on early `Releasedir` | T2, T3 | `internal/local` and `cmd/fs-relay/listing_test.go` (POST and WS) |
| A3 | Server cursor table enforces cap, idle TTL, client-disconnect cleanup, and `(namespace, inode, client)` isolation (`ESTALE` on expired, `EINVAL` on mismatch) | T2 | unit tests in `internal/local/local_test.go` |
| A4 | `readdirs` reads at most `remaining + 1` entries per child dir and omits oversized child dirs instead of returning partial listings or allocating O(N) | T2, T3 | `internal/local` and prefetch unit tests |
| A5 | A burst of >32 evictions during concurrent reads never blocks the WS/join reader, collapses to resync above queue cap, and leaks no goroutines on close | T4 | race-tested burst test in `internal/client/client_test.go` |
| A6 | Mount caches (`body` and `dirs`) evict LRU entries under byte/entry budgets and clean `k.who` with no map leaks | T5 | table tests in `cmd/fs-relay-bind/cache_test.go` |
| A7 | `reads` packs up to `MaxWrite` bytes within the higher inode cap (L5 `MaxPathVector = 128` unchanged); `MaxNamespace` accepts up to 255 bytes and rejects 256 | T1, T2 | table tests in `internal/wire` and `internal/local` |
| A8 | `SPEC.md`, `ROADMAP.md`, `docs/limits.md`, and `docs/changelog.d/protocol-limits.md` match the new behavior | T6 | doc review |
| A9 | `just verify` and `just lint` pass | T7 | exit 0 |

## References

- **Shared Understanding & Fact Sheet**: [`goals/protocol-limits/facts.md`](facts.md)
- **Execution Plan**: [`goals/protocol-limits/plan.md`](plan.md)
- **Limits Catalog**: [`docs/limits.md`](../../docs/limits.md)
- **Roadmap**: [`ROADMAP.md`](../../ROADMAP.md)

## Memory Plan

- **Prime**: run `sila prime` (CLI) or `prime_context` (MCP) at task start and record the briefing timestamp.
- **Recall**: run `sila recall "<symptom or design question>"` before implementation; record each query and match count.
- **Writes**: record at least one `memo`, `lesson`, or `case` grounded to a file in this goal; use a `case` for cursor-based `readdir` pagination and non-blocking coalescing event dispatch.
- **Facts**: run `sila facts verify` before certification and record the exit code and violation delta.
- **Handoff**: run `sila handoff "<summary>" --open="..."` at session end and record the handoff ID.
- **Evidence**: embed a `sila/memory-writes/v1` block under `## Memory Writes`, per `memory-protocol-goal-contract`.

## Done Condition

1. All tasks in `plan.md` are checked (`- [x]`); unchecked tasks block the `implemented` transition.
2. Implementation is committed with `(goals/protocol-limits/goal.md)` or `[goal: protocol-limits]` attribution under a `feat:`, `fix:`, `refactor:`, `perf:`, or `chore:` prefix.
3. Goal is certified (`goals/protocol-limits/certification.json` with `verified: true` or a signed `audit-receipt.json`) and any markdown evidence contains an explicit standalone `Verdict: PASS` declaration.
4. `sila goals --json` reports `status: "implemented"`, `verification_status: "verified"`, and `unverified_count: 0` for delivered goals, with a clean `git status`.
