# Progress: macOS server

Branch `macos-server`, from `agents-docs-changelog` (`e0c320f`), not from
`main`: the goal files and six earlier commits are only on that branch.
The Go code on both is the same for the server.

## T0 Linux baseline

- `cmd/fs-relay/raw_bench_test.go`: `BenchmarkRawRead`, a `/raw` read
  of one window through `httptest` (commit `b70c698`).
- `just sizes <pattern>`: nm sizes of the server, and the inline
  choices. Pattern in `nm-pattern.txt`.
- `bench-before.txt`: `just bench . "./internal/local ./internal/wire
  ./cmd/fs-relay" 10`.
- `nm-before.txt`: `openFlags` and `errnoCode` are inlined, so their
  callers are recorded: `create.func1`, `open.func1`, `rawStatus`.

## T1 Wire numbers

- `internal/wire/errno_{linux,darwin}.go`: `ErrnoToWire`,
  `ErrnoFromWire`. The client table moved here from
  `cmd/fs-relay-bind/errno_darwin.go`.
- `internal/wire/flags*.go`: wire `Open*` and `Rename*` constants;
  `OpenToWire`, `RenameToWire` (identity on Linux).
- Server: `writeCall`, `wsBody`, `rawReply` call `ErrnoToWire`;
  `openFlags` and `rename` test the wire constants.
- Mac client: `Create`, `Open`, `Rename` convert before they send.
- Darwin tests compile with `GOOS=darwin go vet`; they run in the
  `macos-15` job (T6).
- Sizes: all the same, except `main.writeCall` 750 to 751 bytes. Its
  instruction count without NOPs is the same (146 against 148 lines
  of `objdump`, one register move swapped). It is on the error path,
  after `errors.As`. Not on the read, write, lookup, or readdir path.
<!-- BEGIN T2 -->

## T2 `internal/local` on Darwin

- Platform files: `attr_{linux,darwin}.go` (`fsNames`, `utimeNow`,
  `utimeOmit`, `fdPath`), `dir_{linux,darwin}.go` (`renameAt`,
  `unixStat`), `file_{linux,darwin}.go` (`copyLoop`; splice on Linux;
  `Tree.ReadAt`, `Tree.WriteAt` on Darwin). `pipe.go` is now
  `pipe_linux.go`.
- Darwin `fdPath` uses `fcntl(F_GETPATH)` through `unix.FcntlInt` with
  a heap buffer: `x/sys` has no wrapper. `TestDarwinFdPath` checks it
  on `macos-15`.
- Darwin `copyLoop`: `pread`/`pwrite`, 1 MiB buffer.
- Splice tests moved to `splice_linux_test.go`. Rename tests use the
  wire constants.
- `GOOS=darwin go vet ./internal/local` passes for arm64 and amd64.
  Linux sizes: the same as after T1.
<!-- END T2 -->
<!-- BEGIN T3 -->

## T3 `cmd/fs-relay` on Darwin

- `raw_linux.go`: `rawBuf` is an alias of `local.Pipe`; `rawRead`,
  `rawWrite`, `spliceIn`, `spliceOut`, `dupRaw` moved here unchanged;
  `msgMore` is `MSG_MORE`.
- `raw_darwin.go`: `rawBuf` is one buffer and the connection. A read
  puts the reply header in front of the data and sends both in one
  send, in place of `MSG_MORE`. A write reads the data from the
  connection, then calls `Tree.WriteAt`.
- The server window stays as on Linux; `Fsr-Raw-Min: 0` waits for the
  T9 throughput check.
- Tests: `rawFile` and `rawWriteWindow` helpers; the pipe read is in
  `raw_linux_test.go`.
- Finding, outside this goal: a full window spliced into a pipe of
  `len + RawSpare` stalls on a cold connection ("splice: stalled").
  The old test passed only because a memory read ran first. The mount
  sizes its pipe the same way (`cmd/fs-relay-bind/route_linux.go`
  `readPipe`). Recorded as a Sila lesson.
- Linux sizes: the same as after T1.
<!-- END T3 -->
<!-- BEGIN T4 -->

## T4 Volume case and form

- `childKey` (`path.go`) is `child` plus `storedRel`. `lookup`,
  `create`, `remove`, and the old name of `rename` use it. The new
  name of `rename` keeps the request spelling, so a case-only rename
  works. `walker.result` uses `storedPath`.
- `key_linux.go`: both are identities; the compiler inlines them.
- `key_darwin.go`: open with `O_EVTONLY|O_SYMLINK|O_NONBLOCK`, then
  `F_GETPATH`, then take the last name. A file with more than one hard
  link keeps the request name, because `F_GETPATH` can name another
  link.
- Tests on `macos-15` (`key_darwin_test.go`): one inode for `Foo` and
  `foo`, NFC and NFD; unlink by another spelling forgets the entry;
  case-only rename; a hard link keeps its name. Each test skips on a
  case-sensitive volume.
- Not verified yet: that `F_GETPATH` gives the stored form on APFS.
  The `macos-15` run of these tests is the check; if they fail, stop
  and report to the user (plan T4).
- `just sizes-diff e0c320f`: 4 of 394 functions changed:
  `rename.func1` 901 to 874, `renameAt` new (156), `statfs.func1` 628
  to 662, `writeCall` 750 to 751. None is on the read, write, lookup,
  readdir, or raw path.
<!-- END T4 -->
<!-- BEGIN T6 -->

## T6 Build and CI

- `darwin_bins` lists `fs-relay`, so the universal zip holds the
  server.
- `just check-darwin` vets every package (`./...`) for both arches.
- `just test-server`: race tests of `cmd/fs-relay`, `internal/local`,
  `internal/wire`. The `macos` CI job runs it after `test-client`.
- Server tests compare errno with `wire.ErrnoToWire`, so they pass on
  macOS, where `EAGAIN` is 35.
- Linux-only tests: `splice_linux_test.go`, `raw_linux_test.go`.
- `just verify` exit 0; `just lint` no gating rows.
<!-- END T6 -->
<!-- BEGIN T5 -->

## T5 Self-update on a Mac

- `update_linux.go`: `serverAssetName` (the tar.gz, as before) and the
  tar reader, moved from `update.go` unchanged.
- `update_darwin.go`: the asset is `fs-relay-macos-universal.zip`. It
  reads only the `fs-relay` and `fs-relay-bind` entries; others are
  ignored, so no path from the zip is used.
- Decision said "copy the zip code from the client". I wrote a smaller
  reader that returns both binaries, as `extractTarGzBinaries` does,
  because the client reader returns only `fs-relay-bind`.
- Tests: `makeReleaseArchive` per platform; the update and install
  tests use it. Darwin tests check a zip without the server and a zip
  with a `../evil` entry.
- The moves used one ap.py batch: `slurp` + `regex_search` +
  `copy` + `replace`.
<!-- END T5 -->
<!-- BEGIN T10 -->

## T10 Closure (waiting)

- 2026-12-12: the push to `jadmadi/fs-relay` failed with "permission
  denied". Per AGENTS.md the agent stopped and did not try another
  remote. The user will push `macos-server` and open the PR.
- Next: read the `macos` CI job (`just test-client`, `just
  test-server`, `just macos-zip`); fix failures; add the result to the
  "Mac evidence" table; then certify (`sila goals certify macos-server
  --evidence=goals/macos-server/evidence.md`).
- If `key_darwin_test.go` fails because `F_GETPATH` does not give the
  stored spelling, stop and report to the user (plan T4).
<!-- END T10 -->
