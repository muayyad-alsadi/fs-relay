# Goal: macOS client

## Chain of Custody (Isnad)
- **Registered By**: Pending Registration
- **Spec Audited By**: Pending Spec Audit
- **Implemented By**: Pending Implementation
- **Mystery Audited By**: @mystery-auditor | Report: `receipt_macos-client_1796817089`


## Goal Description

Ship `fs-relay-bind` for macOS as `fs-relay-macos-universal.zip`. The
server stays a Linux binary. One host is never both the server and the
macOS mount. A missing or unapproved macFUSE exits 1 with a link to
`docs/howto-macos.md` and does not crash. `fs-relay-bind update` works on
a Mac.

The mount stays the go-fuse v2 node tree on the macFUSE kernel extension.
`lookup` stays the one-name call. `resolve` is added on the server as a
sibling batch call for path-based clients: the libfuse 2 high-level API on Linux, older Python bindings such as fusepy, and later FSKit or scripted clients. The two mounts in this repo are inode-based
and do not send it.

The Linux client is not slower. Every Linux hot function compiles to the
same size, and its benchmarks do not regress.

## Dependencies & Execution Order

- **Mode**: Independent
- **Depends On**: none
- **Sequence**: 8
- **Shape**: ship
- **Tier**: roadmap
- **Memory Protocol**: required

## Decisions fixed before dispatch

| Decision | Value | Reason |
|----------|-------|--------|
| Mount API | go-fuse v2 node tree on the macFUSE kernel extension | Same parent-inode and basename shape as Linux. |
| FSKit | Out of this goal | go-fuse v3 is `v3.0.0-rc1`. Its notify returns `ENOSYS`, and this client depends on `NotifyEntry`. Revisit when v3 is stable and the Mac notify check has a result. |
| `lookup` | Unchanged | One kernel LOOKUP is one parent inode and one name, on Linux and on the kernel extension. |
| `resolve` | Kept as a server method beside `lookup`, for path-based clients: the libfuse 2 high-level API on Linux, older Python bindings such as fusepy, and later FSKit or scripted clients. The code comment and `SPEC.md` say so | A path-based client is handed a full path and has no inode. The go-fuse mounts in this repo get one component per LOOKUP, and a listing already returns inodes, so they do not send it. |
| `resolve` order | Paths sorted in byte order with `slices.Sort`. A prefix sorts before its extensions, so parents come first | `slices.Sort` is pattern-defeating quicksort. It detects sorted input and stays linear. A hand-written quicksort is quadratic on the expected input. |
| Missing paths | `NotFound` names each gap once | The caller marks descendants on a `/` boundary. `foo/bar/ham` does not cover `foo/bar/hammer`. |
| Shared client | One node tree, one `mount`, the same endpoints | **MUST NOT make the Linux client slower.** See the plan's written-in-stone section. |
| Platform split | `_linux.go` and `_darwin.go` file suffixes. Differences are compile-time constants or functions | A `runtime.GOOS` branch still compiles the Linux splice import, and it is a runtime branch on Linux. |
| Archive name | `fs-relay-macos-universal.zip` | One download for Apple silicon and Intel. No `bind` and no version in the name. |
| Archive contents now | Universal `fs-relay-bind` only | The server is Linux-only. A later Darwin server is one more line in the justfile list and one more file in the same zip. |
| How the zip is made | Linux cross-compiles both slices. A `macos-15` job runs `lipo -create`, checks both arches and the arm64 signature, then `ditto -c -k --norsrc --noextattr` | `lipo` is a macOS tool. A bare binary cannot hold a stapled ticket, so the CLI is a zip, not a `.dmg`. |
| Checksums | One `checksums.txt` over the Linux tarballs and the zip, written after both jobs finish | `fs-relay-bind update` looks the asset up in `checksums.txt`. |
| Self-update on Mac | Asset `fs-relay-macos-universal.zip`, read with `archive/zip` | The current name `fs-relay-darwin-<arch>.tar.gz` will never exist. |
| Missing macFUSE | Stat the two helper paths go-fuse uses. Exit 1 with the howto URL. A failed mount on Darwin also prints the URL | Apple silicon needs Recovery, a reboot, and an approval. One vendor URL does not finish that. |
| Finder files | Mount with `noappledouble` and `volname=<namespace>` on Darwin | Keeps `._*` and `.DS_Store` off the Linux server and saves their lookups. |
| Locks on Mac | `EnableLocks` stays on, shared with Linux. Require macFUSE 5.5.0 or newer. If the kernel did not accept the lock capability at mount, warn once with the howto URL | macFUSE 5.5.0 forwards `fcntl` and `flock` locks from the kernel extension to the server, so they cover every mount. On older macFUSE they stay on the Mac, which is silent and unsafe for SQLite across mounts. |
| CI | Linux jobs test the server and cross-vet and cross-build the client. A `macos-15` job runs the client unit tests and makes the zip | A runner cannot be the Linux server and the macOS client at once. Hosted CI cannot load the kernel extension. |

## Out of scope

- A macOS server binary.
- FSKit, go-fuse v3, and cgofuse.
- Replacing `lookup`. A `resolve` caller in `fs-relay-bind`.
- A mounted filesystem test in hosted CI.
- Locks on FSKit. No source says whether FSKit forwards them.
- Timed locks and PID-filtered lock queries. macFUSE does not support them with remote locking.
- Developer ID signing and notarization. The zip is the container, so signing can be added later without renaming it.
- Published macOS benchmark numbers. None exist until a Mac run is recorded in `ROADMAP.md`.

## Files to Touch

- internal/wire/fsrelay.fbs
- internal/wire/fsrelay_generated.go
- internal/wire/wire.go
- internal/wire/fb.go
- internal/wire/wire_test.go
- internal/wire/bench_test.go
- internal/local/resolve.go
- internal/local/call.go
- internal/local/local_test.go
- internal/local/bench_test.go
- internal/client/raw.go
- internal/client/raw_linux.go
- internal/client/raw_darwin.go
- internal/local/resolve_test.go
- internal/local/lock_test.go
- cmd/fs-relay-bind/route.go
- cmd/fs-relay-bind/route_linux.go
- cmd/fs-relay-bind/route_darwin.go
- cmd/fs-relay-bind/route_test.go
- cmd/fs-relay-bind/cli.go
- cmd/fs-relay-bind/unmount_linux.go
- cmd/fs-relay-bind/unmount_darwin.go
- cmd/fs-relay-bind/main.go
- cmd/fs-relay-bind/mount_linux.go
- cmd/fs-relay-bind/mount_darwin.go
- cmd/fs-relay-bind/macfuse.go
- cmd/fs-relay-bind/macfuse_test.go
- cmd/fs-relay-bind/node.go
- cmd/fs-relay-bind/update.go
- cmd/fs-relay-bind/update_linux.go
- cmd/fs-relay-bind/update_darwin.go
- cmd/fs-relay-bind/update_test.go
- cmd/fs-relay-bind/bench_test.go
- cmd/fs-relay-bind/deps_test.go
- cmd/fs-relay-bind/mount_linux_test.go
- cmd/fs-relay-bind/statfs_test.go
- cmd/fs-relay-bind/statfs_linux.go
- cmd/fs-relay-bind/statfs_darwin.go
- cmd/fs-relay-bind/update_linux_test.go
- .ripwire_quality_acks
- justfile
- .github/workflows/ci.yml
- .github/workflows/release.yml
- SPEC.md
- ROADMAP.md
- README.md
- docs/howto-macos.md
- goals/macos-client/progress.md
- goals/macos-client/evidence.md

## References

- **Shared Understanding & Fact Sheet**: [`goals/macos-client/facts.md`](facts.md)
- **Execution Plan**: [`goals/macos-client/plan.md`](plan.md)

## Memory Plan

- **Prime**: run `sila prime` (CLI) or `prime_context` (MCP) at task start and record the briefing timestamp.
- **Recall**: run `sila recall "<symptom or design question>"` before implementation; record each query and match count.
- **Writes**: record at least one `memo`, `lesson`, or `case` grounded to a file in this goal. Use a `case` for the compile-time platform constant pattern.
- **Facts**: run `sila facts verify` before certification and record the exit code and violation delta.
- **Handoff**: run `sila handoff "<summary>" --open="..."` at session end and record the handoff ID.
- **Evidence**: embed a `sila/memory-writes/v1` block under `## Memory Writes`, per `memory-protocol-goal-contract`.

## Done Condition

1. All tasks in `plan.md` are checked (`- [x]`); unchecked tasks block the `implemented` transition.
2. Implementation is committed with `(goals/macos-client/goal.md)` or `[goal: macos-client]` attribution under a `feat:`, `fix:`, `refactor:`, `perf:`, or `chore:` prefix.
3. Goal is certified (`goals/macos-client/certification.json` with `verified: true` or a signed `audit-receipt.json`) and any markdown evidence contains an explicit standalone `Verdict: PASS` declaration.
4. `sila goals --json` reports `status: "implemented"`, `verification_status: "verified"`, and `unverified_count: 0` for delivered goals, with a clean `git status`.
5. `evidence.md` lists each manual Mac check (T7) as run, with its result, or as not run. A check that was not run is not reported as passed.
