# Progress: macOS client

Branch: `feat/macos-client`. Claimed by `claude-opus` (orchestrator).

| Task | Owner | Where | Status |
|------|-------|-------|--------|
| T0 Linux baseline | sonnet | main checkout | done `8de7166` |
| T1 `resolve` server | sonnet | worktree | done `1482360`, merged |
| T2+T3 Darwin build and mount | sonnet | worktree | done `adbccff` `66abfa4`, merged |
| T4 self-update on Mac | haiku | worktree | done `79b6f38`, merged |
| T5 CI and universal zip | haiku | worktree | done `c6aac1f`, merged |
| T6 docs and drift | sonnet | main checkout | done `75fe3da` |
| Wave-2 fixes | sonnet | main checkout | done `2625ef0` `085fb20` `8e348e0` `d471586` |
| Alloc regression fix | sonnet | main checkout | done `76cb034` |
| Linux e2e mount run | sonnet | temp worktree | done, no regression |
| T7 manual Mac checks | none | needs a Mac | listed, not run |
| T8 Linux non-regression gate | orchestrator | final tree | done, see evidence.md |

## Log

- 2026-12-09: goal claimed, branch created, wave 1 started.
- 2026-12-09: wave 1 merged at `c377718`. `go test ./...`, `go test -race ./...`, `just check-darwin`, `just darwin-slices` pass on Linux.
- Resolve: one 32-component `resolve` 135 µs vs 32 `lookup` 2.79 ms (about 20x).
- `KernelSettings()` exists in go-fuse v2.11; the lock warning reads the negotiated INIT flags.
- Open: branch quality delta vs `main` gates on 21 rows (13 in generated code, `fb.go` clones, workflow length). `TestRunBindSelfUpdateClientOnly` assumes Linux asset names and would fail in the macOS job. AC-3.7 `local` test not written. `raw_darwin.go` not in the charter.
- 2026-12-09: wave 2 started: docs (T6) and the fixes above.
- 2026-12-09: wave 2 done. T8 found +1 alloc per wire message; fixed in `76cb034` (builder escaped via a func parameter).
- 2026-12-09: T8 passed: same call targets and inlining, benchmarks within noise, loopback mount within spread. Evidence written, `Verdict: PASS`. Mac checks (T7, AC-5.1/5.2) not run: no Mac.
