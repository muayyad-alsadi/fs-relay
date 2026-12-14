# Facts: Address protocol and cache limits ahead of time

Verified 2026-12-13 on Linux at `da0a8bc` with ripwire and direct file reads.

## Current state of open limits

| Limit | Current code | Behavior today | Risk |
|-------|--------------|----------------|------|
| L2 `readdirs` | `cmd/fs-relay-bind/prefetch.go:38-71` (`prefetchDirs`, `fetchDirs`), `internal/local/dir.go:47-68` (`readdirs`) | Mount sends up to `wire.MaxReads` (32) dir inodes; server calls `listDir` on each with no entry or byte cap | One call can force the server to build 32 full listings in memory |
| L3 `readdir` | `internal/local/dir.go:70-98` (`listDir`), `cmd/fs-relay-bind/handle.go:236-255` (`dirHandle.load`) | Server calls `f.Readdir(-1)` and puts every entry in one `wire.Result.Entries` slice. Mount keeps all entries and attrs in `dirHandle` | A 10M-entry dir allocates ~700 MB on the server and O(N) on the mount |
| L4 `evicts` | `internal/client/client.go:50-69`, `internal/client/ws.go:66,399-402`, `internal/client/join.go:120-129`, `cmd/fs-relay-bind/cache.go:66-78` | Channel capacity is 32. When full, `send` blocks the WS and join readers. On WS, replies wait behind the blocked reader | If `kernel.loop` blocks in FUSE `NotifyEntry`/`NotifyContent` waiting on a FUSE op that waits on a WS reply, the mount stalls |
| L8 `reads` | `cmd/fs-relay-bind/prefetch.go:10-29`, `internal/local/file.go:131-168`, `internal/wire/wire.go:34-40` | Stops at 32 files (`MaxReads`) or `MaxWrite` (1 MiB). Note: `MaxPathVector = 4 * MaxReads` couples L5 to `MaxReads` | Tiny files (<32 KiB) under-fill `MaxWrite`; raising `MaxReads` without decoupling `MaxPathVector` would silently alter L5 |
| L13 `MaxNamespace` | `internal/wire/wire.go:23,277-282` (`CheckNS`) | Caps namespace length at 64 bytes | Arbitrary limit below POSIX/APFS `NAME_MAX` (255 bytes) |
| L14 caches | `cmd/fs-relay-bind/cache.go:13-16,82-102,195-214` (`maxHeld = 64 << 20`, `maxDirs = 8192`) | When full, `rememberBlob` and `rememberDir` return early without eviction. `k.dirs` has no entry/byte cap. `k.who` maps `(parent, name) -> ino` | First entries stay cached forever; 8,192 large dirs can exceed intended memory; evicting `body` without cleaning `k.who` would leak map keys |

## Wire, schema, and FUSE facts

| Fact | Where |
|------|-------|
| FlatBuffers schema lives in `internal/wire/fsrelay.fbs` and regenerates `internal/wire/fsrelay_generated.go` via `just flatc` | `justfile:209-212`, `internal/wire/fsrelay.fbs` |
| `FbParams` and `wire.Params` have no cursor field today; `FbResult` and `wire.Result` have no `next` field today | `internal/wire/fsrelay.fbs:49-100`, `internal/wire/wire.go:126-195` |
| `MaxReply` (1 GiB) bounds mount reply reads; `MaxBody` (~1.06 MB) bounds server request reads | `internal/wire/wire.go:25-30` |
| `dirHandle` implements `fs.FileReaddirenter`, `fs.FileLookuper`, `fs.FileReleasedirer`, and `fs.FileSeekdirer`. `Lookup` already falls back to `d.parent.Lookup` on a miss. `Releasedir` is currently a no-op | `cmd/fs-relay-bind/handle.go:204-297` |
| `opendir` already exists on the server (`internal/local/dir.go:208-234`), though `dirHandle` does not call it today | `internal/local/dir.go:208-234`, `cmd/fs-relay-bind/handle.go:294-297` |
| `readdir` runs inside `t.withR` (`t.op.RLock()`). Acquiring `t.op.RLock()` per page avoids holding the read lock across an entire multi-page walk | `internal/local/dir.go:38-45`, `internal/local/tree.go:23` |

## Key technical traps (from inversion review)

- **Stateless name-sorted paging fails L3:** sorting by name requires
  reading all entries (`Readdir(-1)`) into server RAM first, defeating
  the memory bound on a 10M-entry directory. Incremental `f.Readdir(n)`
  uses O(page) RAM.
- **Exact-page boundary trap:** `f.Readdir(n)` on a dir with exactly `n`
  entries returns `n, nil` (not `io.EOF`). Reading `n + 1` (or peeking 1)
  lets the server close the fd immediately on page 1 when there are no
  more entries.
- **Early close trap (`ls | head`):** if `dirHandle.Releasedir` stays a
  no-op, early closes leave server cursors open until TTL. Closing an
  active cursor in `Releasedir` prevents fd exhaustion.
- **Mount O(N) trap:** accumulating all pages in `dirHandle.ents` and
  `dirHandle.attrs` would still use O(N) mount RAM. Keeping only the
  current page bounds both ends to O(page).
- **Unbounded queue trap (L4):** an unbounded event queue with a stalled
  consumer can grow RAM without limit. Coalescing `(Parent, Name)` and
  collapsing to a single resync at a queue cap bounds RAM and never
  blocks the reader.
- **L5 coupling trap:** `MaxPathVector = 4 * MaxReads` in
  `internal/wire/wire.go:40`. Decouple `MaxPathVector = 128` before
  raising `reads` batch count.

## Architectural Invariants & Constraints

- Five packages only (`cmd/fs-relay`, `cmd/fs-relay-bind`, `internal/wire`,
  `internal/local`, `internal/client`). No sixth package.
- Standard library first; no new dependencies without user approval.
- Run `just flatc`, `just lint`, `just complexity <pkg>`, and `just verify`
  through `just`, not raw `go` or `flatc`.
- Table-driven unit tests with `t.Helper()` and `t.TempDir()`. No
  `time.Sleep`.

## Git Pin Points
- goal created: `da0a8bc`
- goal claimed: `da0a8bc`
