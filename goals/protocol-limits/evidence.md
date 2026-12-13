# Evidence: Address protocol and cache limits ahead of time

Verdict: PASS

## Summary

Implemented cursor-based `readdir` pagination (L3), budgeted `readdirs`
prefetching (L2), a non-blocking coalescing mount event queue (L4), LRU
eviction for mount `body` and `dirs` caches (L14), byte-packed `reads`
batches up to 256 inodes / 1 MiB (L8), and 255-byte `MaxNamespace` (L13)
on branch `protocol-limits`.

## Acceptance Criteria Verification

| # | Criterion | Proof | Result |
|---|-----------|-------|--------|
| A1 | `readdir` paginates with `Cursor`/`Next`; small & exact-page dirs finish in 1 call with 0 cursor state | `TestCursorAndNextRoundTrip`, `TestReaddirPagination` | PASS |
| A2 | Multi-page dir streams all entries with O(page) server & mount RAM and closes cursor on early `Releasedir` | `TestListingLargerThanMaxBody` (POST + WS), `TestDirHandlePaginationAndEarlyRelease` | PASS |
| A3 | Cursor table enforces cap, TTL, client-disconnect cleanup, and `(ns, ino, client)` isolation | `TestReaddirCursorLifecycle` | PASS |
| A4 | `readdirs` reads at most `remaining + 1` entries per child dir and omits oversized dirs | `TestReaddirsBudgetSkipsOversized` | PASS |
| A5 | >32 eviction burst never blocks WS/join reader, collapses to resync at cap, zero goroutine leaks | `TestWSEvictBurstDoesNotBlockReplies`, `TestEvictQueueCoalescesAndCollapses` (`-race`) | PASS |
| A6 | Mount `body` and `dirs` caches evict LRU entries under byte/entry budgets and clean `k.who` | `TestBlobLRUEvictionAndWhoCleanup`, `TestDirLRUEvictionAndEntryBudget` | PASS |
| A7 | `reads` packs >32 tiny files up to `MaxWrite` (L5 `MaxPathVector=128` unchanged); `MaxNamespace` 255 | `TestReadsPacksBeyondOld32Cap`, `TestCheckNS` | PASS |
| A8 | Docs & changelog updated (`SPEC.md`, `ROADMAP.md`, `docs/limits.md`, `docs/changelog.d/protocol-limits.md`) | Updated in commit | PASS |
| A9 | `just lint` and `just verify` pass | `just lint` (gating=0), `just verify` (check + race + darwin arm64/amd64 vet) exit 0 | PASS |

## Command Outputs

- `just flatc`: exit 0
- `just lint`: exit 0 (`gating="0"`)
- `just verify`: exit 0 (`gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race ./...`, `GOOS=darwin GOARCH=arm64/amd64 go vet ./...`)
- `just complexity internal/wire`: max ccx 7
- `just complexity internal/local`: all touched functions <= ccx 13
- `just complexity internal/client`: all touched functions <= ccx 14
- `just complexity cmd/fs-relay-bind`: all touched functions <= ccx 9

## Memory Writes

```yaml
schema: sila/memory-writes/v1
prime:
  ran: true
  timestamp: "2026-12-13T21:11:00+03:00"
recall:
  - query: "limits readdir evicts"
    matches: 1
  - query: "readdir pagination evicts lru"
    matches: 0
writes:
  - kind: memo
    id: fact_2e8aa448
    files: ["docs/limits.md", "ROADMAP.md", "goals/protocol-limits/goal.md"]
  - kind: case
    id: fact_fddf977b
    files: ["internal/local/dir.go", "internal/client/client.go", "cmd/fs-relay-bind/cache.go"]
facts_verify:
  exit_code: 0
  blocks_verified: 79
handoff:
  id: hoff_6e13739cfbc3
```
