# Plan: Address protocol and cache limits ahead of time

Read `facts.md` and `goal.md` first. All design decisions are fixed in
`goal.md`. Work on a feature branch from `main`. Use ripwire (`--impact`,
`--uses`) before changing any symbol, and use `.agents/ap.py` for edits.

## Execution Steps

- [x] **T1 Wire schema, pagination constants, L8/L13 limits**:
  - Add `cursor:string` to `FbParams` and `next:string` to `FbResult` in
    `internal/wire/fsrelay.fbs` (plus `Cursor` in `wire.Params` and
    `Next` in `wire.Result`).
  - Define page budget constants in `internal/wire/wire.go` (entries and
    bytes per `readdir` page, and batch budget for `readdirs`).
  - Decouple `MaxPathVector = 128` explicitly so L5 is unchanged; raise
    `reads` inode cap (L8) so tiny files pack up to `MaxWrite` bytes.
  - Raise `MaxNamespace` from 64 to 255 (L13).
  - Run `just flatc` and wire encode/decode in `internal/wire/fb.go`.
  - Add round-trip, corrupt-input, and 255/256-byte namespace table tests
    in `internal/wire/wire_test.go`.
- [x] **T2 Server-side paged `readdir` (L3), budgeted `readdirs` (L2), and L8 `reads`**:
  - Replace `f.Readdir(-1)` in `internal/local/dir.go` with incremental
    `f.Readdir(n)` bounded by page entry and byte limits, acquiring
    `t.op.RLock()` per page.
  - Peek 1 extra entry at the page boundary so small and exact-page dirs
    close the fd at once and return `Next: ""` with zero cursor state.
  - For multi-page dirs, store the open dir stream (plus any 1 lookahead
    entry) under an opaque cursor token in a bounded per-tree table: hard
    cap, idle TTL, `(namespace, inode, client)` isolation, cleanup on
    final page, `releasedir` with `Cursor`, and client disconnect. Return
    `ESTALE` on expired cursor and `EINVAL` on malformed/mismatched cursor.
  - Update `readdirs` to pass the remaining entry/byte budget into
    `f.Readdir(remaining + 1)` so oversized child dirs abort in
    O(remaining) and are omitted cleanly (never partial).
  - Update `reads` in `internal/local/file.go` to accept the raised inode
    cap while still breaking at `MaxWrite`.
  - Add table-driven tests in `internal/local/local_test.go` covering
    empty, 1-page, exact-boundary, and multi-page dirs, cursor cap/TTL/
    early-release/disconnect/isolation, `readdirs` budget skipping, and
    L8 tiny-file batch packing.
- [x] **T3 Mount-side paged `dirHandle` and `prefetchDirs` (L2, L3, L8)**:
  - Update `dirHandle` in `cmd/fs-relay-bind/handle.go` to fetch pages
    through `Next` on demand in `Readdirent`, replacing (not accumulating)
    `d.ents` and `d.attrs` per page so mount RAM stays O(page).
  - Close any active server cursor (`d.next != ""`) in
    `dirHandle.Releasedir` and reset cleanly in `Seekdir(0)`.
  - Run `prefetch`/`prefetchDirs` only on single-page dirs (`Next == ""`)
    to prevent prefetch storms on giant directories; update `prefetch`
    for the raised L8 inode cap and `prefetchDirs` for budgeted `readdirs`.
  - Update `cmd/fs-relay/listing_test.go` to verify multi-page listings
    and early closes over both HTTP POST and WebSocket transports.
- [x] **T4 Non-blocking coalescing mount event queue (L4)**:
  - Write a stress test in `internal/client/client_test.go` sending a
    burst of >32 evictions while concurrent `Call` requests run over
    WebSocket with a paused consumer.
  - Replace the blocking fixed-size `evicts` send in
    `internal/client/client.go`, `internal/client/ws.go`, and
    `internal/client/join.go` with a non-blocking coalescing queue that
    deduplicates `(Parent, Name)`, collapses pending items to a single
    resync (`wire.Change{}`) when full (e.g. 4,096 cap), and exits its
    pump goroutine cleanly on `Close()`/`ctx.Done()`.
  - Verify under `just race` that the burst test finishes with no stall,
    bounded memory, and zero goroutine leaks.
- [x] **T5 LRU eviction for mount caches (L14)**:
  - Add LRU eviction to `body` (under `maxHeld`, removing matching
    `k.who` entries on eviction) and `dirs` (under `maxDirs` and a total
    dir-entry budget) in `cmd/fs-relay-bind/cache.go`.
  - Ensure `blob` and `dir` hits promote entries, `resync` resets LRU
    state, and `forgetName`/`forgetIno`/`drop` leave no stale keys.
  - Add table-driven tests in `cmd/fs-relay-bind/cache_test.go` proving
    LRU eviction, `k.who` cleanup, and dir-entry budget enforcement.
- [x] **T6 Documentation & Changelog**:
  - Update `SPEC.md` with `readdir` cursor pagination (`Cursor`/`Next`,
    `releasedir` cursor close, `ESTALE`/`EINVAL`), `readdirs` budget,
    `reads` cap, and `MaxNamespace` 255.
  - Update `docs/limits.md` and `ROADMAP.md` to move L2, L3, L4, L8, L13,
    and L14 to Fixed / Planned and document the risk-direction principle.
  - Add `docs/changelog.d/protocol-limits.md` written for sysadmins.
- [x] **T7 Verification & Quality Gate**:
  - Run `just lint`, `just complexity` on every changed package, and
    `just verify`.
  - Record at least one `sila case` / `sila memo`, run `sila facts
    verify`, and write `goals/protocol-limits/evidence.md` with
    `Verdict: PASS` and a `sila/memory-writes/v1` block.
- [x] **T8 Closure**:
  - Check all completed tasks in `goals/protocol-limits/plan.md`.
  - Commit with `[goal: protocol-limits]` under `feat:` or `fix:`.
  - Run `sila goals certify protocol-limits --evidence=goals/protocol-limits/evidence.md`.
  - Run `sila goals` to reconcile `goals/README.md`, commit the receipts,
    and confirm `sila goals --json` reports `status: "implemented"`,
    `verification_status: "verified"`, and `unverified_count: 0` with a
    clean `git status`.
