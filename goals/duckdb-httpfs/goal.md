# Goal: Add authenticated HTTP Range file serving for DuckDB httpfs

## Goal Description

Close GitHub issue 47 (`muayyad-alsadi/fs-relay`, ticket 47): enable DuckDB's
`httpfs` extension and standard HTTP range clients to read Parquet, CSV, and
regular files directly from a namespace over HTTP
(`GET /http/{ns}/{path...}` and `HEAD /http/{ns}/{path...}`) behind Bearer
token authentication, race-free root confinement in `internal/local`, strong
`ETag` / `If-Range` support, and zero-copy `sendfile(2)` via `http.ServeContent`.

## Dependencies & Execution Order
- **Mode**: Independent (disjoint, parallelizable)
- **Depends On**: none
- **Sequence**: -
- **Shape**: ship
- **Tier**: roadmap
- **Memory Protocol**: required

## Out of scope

- Directory listings, HTML browsing, or file uploads (belongs to #48 `admin-web-ui`).
- Changing `/fs/{ns}`, `/ws/{ns}`, or `/raw/{ns}`.
- Adding a sixth Go package or any third-party dependency.
- TLS termination or user accounts.

## Files to Touch
- internal/local/path.go
- internal/local/local_test.go
- cmd/fs-relay/serve.go
- cmd/fs-relay/httpfs.go
- cmd/fs-relay/httpfs_test.go
- SPEC.md
- ROADMAP.md
- README.md
- docs/changelog.d/duckdb-httpfs.md

## References
- **Shared Understanding & Fact Sheet**: [`goals/duckdb-httpfs/facts.md`](facts.md)
- **Execution Plan**: [`goals/duckdb-httpfs/plan.md`](plan.md)
- GitHub Issue #47 (`muayyad-alsadi/fs-relay#47`) and Discussion #41 (Option 1)
- `ROADMAP.md` lines 8–16

## Memory Plan
- **Prime**: run `sila prime` (CLI) or `prime_context` (MCP) at task start and record the briefing timestamp.
- **Recall**: run `sila recall "<symptom or design question>"` before implementation; record each query and match count.
- **Writes**: record at least one `memo`, `lesson`, or `case` grounded to a file in this goal; use a `case` when the goal introduces a reusable mechanism.
- **Facts**: run `sila facts verify` before certification and record the exit code and violation delta.
- **Handoff**: run `sila handoff "<summary>" --open="..."` at session end and record the handoff ID.
- **Evidence**: embed a `sila/memory-writes/v1` block under `## Memory Writes`, per `memory-protocol-goal-contract`.

## Done Condition
1. All tasks in `plan.md` are checked (`- [x]`); unchecked tasks block the `implemented` transition.
2. `just verify` and `just lint` pass, plus `just complexity internal/local` and `just complexity cmd/fs-relay`.
3. Implementation is committed with `(goals/duckdb-httpfs/goal.md)` or `[goal: duckdb-httpfs]` attribution under a `feat:`, `fix:`, `refactor:`, `perf:`, or `chore:` prefix.
4. Goal is certified (`goals/duckdb-httpfs/certification.json` with `verified: true` or a signed `audit-receipt.json`) and `goals/duckdb-httpfs/evidence.md` contains an explicit standalone `Verdict: PASS` declaration.
5. `sila goals --json` reports `status: "implemented"`, `verification_status: "verified"`, and `unverified_count: 0` for delivered goals, with a clean `git status`.
