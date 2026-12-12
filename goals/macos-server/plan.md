# Plan: macOS server

Read `facts.md` and `goal.md` first. All decisions are fixed in
`goal.md`. T1 lands first, in its own commit and release.
Work on a branch from `main`. Do T0
on `main` first: it is the baseline.

We own the client and the server. Keep no backward compatibility: change
either end when it helps, and ship both in one release.

## Written in stone

**MUST NOT make the Linux server slower.**

1. A platform difference is a `_linux.go`/`_darwin.go` file, or a
   constant or function in one. No `runtime.GOOS`, no flag, no field
   read at run time to pick a platform.
2. On Linux, every wire-number conversion is the identity and compiles
   away. Nothing new runs per call on the Linux read, write, lookup, or
   readdir path.
3. Linux keeps `splice(2)`, the pipe pool, and `copy_file_range(2)`.
4. The Linux server hot functions keep their compiled size (T8).
5. No sixth package. Shared code goes in `internal/wire` or
   `internal/local`.

Use ripwire before you open a file: `--impact` and `--uses` before you
move or change a function. Use `.agents/ap.py` for edits.

## Execution Steps

- [ ] **T0 Linux baseline** (on `main`):
  `just bench . "./internal/local ./internal/wire" 10` into
  `goals/macos-server/bench-before.txt`. `go tool nm -size` of the
  `fs-relay` binary, filtered to the hot functions in `facts.md`, into
  `goals/macos-server/nm-before.txt`. `cmd/fs-relay` has no
  benchmarks: add `cmd/fs-relay/raw_bench_test.go`, a `/raw` read with
  `httptest`, in a `test:` commit first. Record the callers of
  `openFlags` and `errnoCode` too, and the `-gcflags=-m` inline lines
  for both.
- [ ] **T1 Wire numbers** (server and Mac client):
  - errno: move the client table to `internal/wire/errno_darwin.go`;
    add the identity `errno_linux.go`; the three server sites and the
    client call it.
  - open flags: `internal/wire/flags_*.go` both ways; the Mac client
    converts in `Open` and `Create`; the server in `openFlags`.
  - rename flags: wire to host in `internal/local/dir_*.go`.
  - Darwin errno with no 1:1 match: `ENOATTR` to `ENODATA`; `ENOTSUP`
    and `EOPNOTSUPP` to 95; any other unknown code to `EIO`.
  - Table tests for each direction and each platform, for every errno
    that `internal/local` can return.
  - Commit and release T1 alone, before T2.
- [ ] **T2 `internal/local` on Darwin**: statfs, timestamps, `utimes`,
  `rename` with `RENAME_EXCL`, `copyfilerange` per the decision, no
  splice and no pipe pool. `GOOS=darwin` builds for both arches.
- [ ] **T3 `cmd/fs-relay` on Darwin**: `/raw` without `MSG_MORE` and
  without `SpliceMove`, with `pread`/`pwrite`. Send the frame header
  and data in one `writev`, or set `TCP_NOPUSH`, in place of
  `MSG_MORE`. The `/raw` answer is
  the only signal to the client. Serve a window. If a Mac run (T9)
  shows the buffered path is not faster than the envelope, send
  `Fsr-Raw-Min: 0`. Builds for both arches.
- [ ] **T4 Volume case and form**: on Darwin, key inodes on the real
  path from `fcntl(F_GETPATH)` (`key_darwin.go`). Linux keeps the
  request string (`key_linux.go`, identity). Test on `macos-15`:
  `Foo` and `foo`, NFC and NFD `é`, get one inode. If `F_GETPATH`
  does not give the stored form, stop and report to the user.
- [ ] **T5 Self-update on a Mac** (last; MAY move to a later release):
  `fs-relay update` reads the universal zip, per the decision.
  `update_linux.go` keeps the tar.gz.
- [ ] **T6 Build and CI**: add `fs-relay` to `darwin_bins`; extend
  `check-darwin` to `./cmd/fs-relay ./internal/local`; a `macos-15`
  job runs `go test -race ./internal/local ./internal/wire
  ./cmd/fs-relay` through a `just` recipe. Mark Linux-only tests
  (splice, pipe size) with `_linux_test.go`.
- [ ] **T7 Docs**: `SPEC.md` (Linux numbers on the wire, both ends
  convert), `ROADMAP.md`, `README.md`, `docs/howto-macos.md` (start
  the server; the volume rule; Full Disk Access for folders under
  `~/Documents` or `~/Desktop`; the firewall prompt on first listen),
  and `docs/changelog.d/macos-server.md` (the Mac server, and the Mac
  client open-flag fix).
- [ ] **T8 Linux non-regression gate**: compare with T0: the same nm
  sizes, no benchmark regression (benchstat). `just verify` and
  `just lint` pass.
- [ ] **T9 Manual Mac checks** (needs a Mac; record each as run or
  not run):
  - a Linux mount and a Mac mount on a Mac server;
  - a Mac mount on a Linux server: `O_APPEND`, `O_TRUNC`, `O_SYNC`
    opens behave (the open-flag fix);
  - create, rename with `NOREPLACE`, `EAGAIN` on a held lock;
  - SQLite across two mounts; a large read and write;
  - `/raw` against the envelope throughput (decides T3);
  - on the default APFS volume, `Foo` and `foo` open one file, and one inode.
- [ ] **T10 Closure**: (1) check all completed tasks in this file;
  (2) commit with `[goal: macos-server]` under `feat:`, `fix:`,
  `refactor:`, `perf:`, or `chore:`; (3) `sila goals certify
  macos-server --evidence=goals/macos-server/evidence.md` with
  `Verdict: PASS`, and CI evidence and Mac evidence in separate lists;
  (4) `sila goals`, commit `goals/README.md` and the
  receipts; check `sila goals --json` reports `unverified_count: 0`.
