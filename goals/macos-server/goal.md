# Goal: macOS server

## Goal Description

Ship the server, `fs-relay`, for macOS. It goes into the same
`fs-relay-macos-universal.zip` as `fs-relay-bind`. A Linux or a Mac mount
can use a Mac server, and it sees the same files, errors, and locks as with
a Linux server.

The Mac client sends correct open flags and shares one errno table with
the server. We own the client and the server: no backward
compatibility is kept. They ship together.

The Linux server is not slower. Its hot functions keep their compiled size,
and its benchmarks do not regress.

## Dependencies & Execution Order

- **Mode**: Dependent (requires prerequisite goals)
- **Depends On**: macos-client
- **Sequence**: 9
- **Shape**: ship
- **Tier**: roadmap
- **Memory Protocol**: required

## Decisions fixed before dispatch

| Decision | Value | Reason |
|----------|-------|--------|
| Platform split | `_linux.go` and `_darwin.go` files. A difference is a constant or a small function. No `runtime.GOOS` | The Sila case "Per-platform behaviour without slowing Linux" (`fact_df53ee83`), used by `macos-client` |
| Wire numbers | The wire stays Linux numbers: errno, open flags, rename flags, lock types. The Darwin server converts at its edge. On Linux the conversion is the identity and compiles away | On Linux every conversion is the identity and costs nothing. The Mac is the only side that pays |
| Errno on the wire | One errno table in `internal/wire` (`errno_linux.go` identity, `errno_darwin.go` table), both ways. The server sites `serve.go`, `ws.go`, `raw.go` and the Mac client use it. The client table in `cmd/fs-relay-bind/errno_darwin.go` moves there | Today the server sends `uint32(n)` of the host errno, and the client has its own table. Darwin codes with no 1:1 Linux match: `ENOATTR` 93 goes to `ENODATA` 61; `ENOTSUP` 45 and `EOPNOTSUPP` 102 both go to 95. Any other unknown code goes to `EIO` |
| Open flags on the wire | `internal/wire` converts open flags both ways, per platform. The Mac client converts host to wire in `Open` and `Create`. The Mac server converts wire to host in `openFlags` | The Mac client sends Darwin bits today (`facts.md`). Darwin `O_SYNC` is Linux `O_EXCL`; Darwin `O_TRUNC` is Linux `O_APPEND` |
| Compatibility | None. Change the wire, the handshake, or the zip layout when it helps. No version gate | We own both ends. They ship in one release |
| Data path | Linux keeps `splice(2)`, pipes, and `copy_file_range(2)`. Darwin uses `pread`/`pwrite` with a buffer for `/raw` | Darwin has no `splice` and no `copy_file_range` |
| `rename` | `RENAME_NOREPLACE` maps to `renameatx_np(RENAME_EXCL)` on Darwin | `x/sys/unix` has `RenameatxNp` and `RENAME_EXCL` for Darwin |
| Archive | `fs-relay` is one more line in `darwin_bins`. Same zip name | Planned in `macos-client`: "one more line in the justfile list" |
| CI | A `macos-15` job runs the server unit tests (`internal/local`, `cmd/fs-relay`) | The server tests use temp folders and `httptest`. They need no FUSE, so hosted CI can run them |
| Ship order | T1 (errno and open flags, client and server) lands first, in its own commit and release. Then T2–T9. T5 self-update comes last and MAY move to a later release | T1 fixes a likely bug that Mac users have today with a Linux server. It does not need the server port. A smaller goal stalls less |
| Case- and form-insensitive volume (the APFS default) | Run on it. On Darwin only, the inode key is the real path from `fcntl(F_GETPATH)` on the looked-up file, not the request string. On Linux the key stays the request string | Refusing would block the default Mac volume. `F_GETPATH` is in `x/sys` (`0x32`); it adds no dependency (`x/text` would need approval) and costs nothing on Linux |
| `copyfilerange` on Darwin | A `pread`/`pwrite` loop on the server. Not `ENOSYS` | The copy runs from one server file to another, so the data stays off the network. With `ENOSYS` the Linux kernel reads the data over the network and writes it back |
| Self-update of the server on a Mac | Copy the zip code from `cmd/fs-relay-bind/update_darwin.go` | `AGENTS.md` forbids a sixth package. The zip layout MAY change, because no old client reads it |
| Service start on a Mac | A howto line only. No `launchd` plist | Small scope |
| Evidence | `evidence.md` has two lists: what CI proves, and what needs a Mac (T9). A T9 check without a Mac run is "not run", never "pass" | Hosted macOS CI cannot mount FUSE |

## Out of scope

- A `launchd` installer.
- APFS clones (`fclonefileat`) for `copyfilerange`. A later goal MAY add them.
- Published macOS server benchmark numbers. None exist until a Mac run is
  recorded in `ROADMAP.md`.
- Client changes other than the shared errno table and open flags.

## Files to Touch

- internal/wire/errno.go
- internal/wire/errno_linux.go
- internal/wire/errno_darwin.go
- internal/local/attr.go
- internal/local/attr_linux.go
- internal/local/attr_darwin.go
- internal/local/dir.go
- internal/local/file.go
- internal/local/file_linux.go
- internal/local/file_darwin.go
- internal/local/pipe.go
- internal/wire/flags.go
- internal/wire/flags_linux.go
- internal/wire/flags_darwin.go
- internal/wire/errno_test.go
- internal/local/dir_linux.go
- internal/local/dir_darwin.go
- internal/local/tree.go
- internal/local/key_linux.go
- internal/local/key_darwin.go
- internal/local/local_test.go
- cmd/fs-relay/serve.go
- cmd/fs-relay/ws.go
- cmd/fs-relay/raw.go
- cmd/fs-relay/raw_linux.go
- cmd/fs-relay/raw_darwin.go
- cmd/fs-relay/raw_bench_test.go
- cmd/fs-relay/update.go
- cmd/fs-relay/update_linux.go
- cmd/fs-relay/update_darwin.go
- cmd/fs-relay-bind/errno_darwin.go
- cmd/fs-relay-bind/errno_darwin_test.go
- cmd/fs-relay-bind/node.go
- cmd/fs-relay/main.go
- justfile
- .github/workflows/ci.yml
- .github/workflows/release.yml
- SPEC.md
- ROADMAP.md
- README.md
- docs/howto-macos.md
- docs/changelog.d/macos-server.md
- goals/macos-server/progress.md
- goals/macos-server/evidence.md

## Acceptance Criteria

| # | Criterion | Task | Proof |
|---|-----------|------|-------|
| A1 | `GOOS=darwin` builds `fs-relay` for arm64 and amd64 | T2, T3 | `just check-darwin` |
| A2 | One errno table, used by the server and the Mac client; unknown codes go to `EIO` | T1 | table tests, both ways, for every errno `internal/local` can return |
| A3 | Open flags convert on the Mac client and the Mac server | T1 | table tests; T9 open with `O_APPEND` |
| A4 | `NOREPLACE` rename fails with `EEXIST` on a Mac server | T2 | `internal/local` test on `macos-15` |
| A5 | On a case- and form-insensitive folder, `Foo` and `foo`, and NFC and NFD `é`, get one inode | T4 | test on `macos-15` |
| A6 | The universal zip holds `fs-relay`; `fs-relay update` reads it | T5, T6 | `just macos-zip`; update test |
| A7 | Linux hot functions and their callers keep their size; no benchmark regression, `/raw` included | T0, T8 | nm diff; benchstat |
| A8 | `just verify` and `just lint` pass | T8 | exit 0 |
| A9 | Each manual Mac check is reported as run or not run | T9 | `evidence.md` |

## References

- **Shared Understanding & Fact Sheet**: [`goals/macos-server/facts.md`](facts.md)
- **Execution Plan**: [`goals/macos-server/plan.md`](plan.md)
- **Model goal**: [`goals/macos-client/`](../macos-client/goal.md)

## Memory Plan

- **Prime**: run `sila prime` at task start and record the briefing timestamp.
- **Recall**: run `sila recall "<symptom or design question>"` before implementation; record each query and match count. Start with `sila case show fact_df53ee83`.
- **Writes**: record at least one `memo`, `lesson`, or `case` grounded to a file in this goal. Use a `case` for the wire-number conversion at the server edge.
- **Facts**: run `sila facts verify` before certification and record the exit code and violation delta.
- **Handoff**: run `sila handoff "<summary>" --open="..."` at session end and record the handoff ID.
- **Evidence**: embed a `sila/memory-writes/v1` block under `## Memory Writes`, per `memory-protocol-goal-contract`.

## Done Condition

1. All tasks in `plan.md` are checked (`- [x]`); unchecked tasks block the `implemented` transition.
2. Implementation is committed with `(goals/macos-server/goal.md)` or `[goal: macos-server]` attribution under a `feat:`, `fix:`, `refactor:`, `perf:`, or `chore:` prefix.
3. Goal is certified (`goals/macos-server/certification.json` with `verified: true` or a signed `audit-receipt.json`) and any markdown evidence contains an explicit standalone `Verdict: PASS` declaration.
4. `sila goals --json` reports `status: "implemented"`, `verification_status: "verified"`, and `unverified_count: 0` for delivered goals, with a clean `git status`.
5. `evidence.md` lists each manual Mac check (T9) as run, with its result, or as not run. A check that was not run is not reported as passed. CI evidence and Mac evidence are in separate lists.
